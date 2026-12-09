package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

func TestExtractDirectPathFromURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "preserves auth query params on full mmg URL",
			in:   "https://mmg.whatsapp.net/v/t62.7119-24/822639356_1806020913821786_698793602018588948_n.enc?ccb=11-4&oh=01_Q5Aa&oe=695ABC&_nc_sid=5e03e0",
			want: "/v/t62.7119-24/822639356_1806020913821786_698793602018588948_n.enc?ccb=11-4&oh=01_Q5Aa&oe=695ABC&_nc_sid=5e03e0",
		},
		{
			name: "keeps already-relative direct path intact",
			in:   "/o1/v/t24/f2/m233/AQPN8b?ccb=9-4&oh=01_abc&oe=695DEF",
			want: "/o1/v/t24/f2/m233/AQPN8b?ccb=9-4&oh=01_abc&oe=695DEF",
		},
		{
			name: "handles URL without query string",
			in:   "https://mmg.whatsapp.net/v/t62.7119-24/file_n.enc",
			want: "/v/t62.7119-24/file_n.enc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractDirectPathFromURL(tc.in); got != tc.want {
				t.Fatalf("extractDirectPathFromURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestGetMediaInfoFromDB_FallbackByIDForLinkedJID(t *testing.T) {
	store := newTestMessageStore(t)
	ctx := context.Background()

	phoneJID := "6281249359917@s.whatsapp.net"
	lidJID := "238770251104327@lid"
	ts := time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC)

	if err := store.StoreChat(phoneJID, "Sam", ts); err != nil {
		t.Fatalf("StoreChat failed: %v", err)
	}
	mediaURL := "https://mmg.whatsapp.net/v/t62.7119-24/doc_n.enc?ccb=11-4&oh=01_abc&oe=695DEF"
	key := make([]byte, 32)
	sha := make([]byte, 32)
	encSha := make([]byte, 32)
	if err := store.StoreMessage("DOC1", phoneJID, "6281249359917", "proposal", ts, false, "document", "proposal.pdf", mediaURL, key, sha, encSha, 12345); err != nil {
		t.Fatalf("StoreMessage failed: %v", err)
	}

	// Caller queries using the linked LID while the row is stored under the phone JID
	info, err := getMediaInfoFromDB(ctx, nil, store, "DOC1", lidJID)
	if err != nil {
		t.Fatalf("getMediaInfoFromDB failed on linked JID: %v", err)
	}
	if info.chatJID != phoneJID {
		t.Fatalf("expected resolved chatJID %q, got %q", phoneJID, info.chatJID)
	}
	if info.mediaType != "document" || info.filename != "proposal.pdf" || info.url != mediaURL || info.fileLength != 12345 {
		t.Fatalf("unexpected mediaInfo: %+v", info)
	}

	// Also verify NULL columns do not break GetMediaInfo scanning
	if err := store.StoreMessage("INCOMPLETE1", phoneJID, "6281249359917", "", ts, false, "image", "img.jpg", "", nil, nil, nil, 0); err != nil {
		t.Fatalf("StoreMessage incomplete failed: %v", err)
	}
	incInfo, err := getMediaInfoFromDB(ctx, nil, store, "INCOMPLETE1", phoneJID)
	if err != nil {
		t.Fatalf("getMediaInfoFromDB failed for incomplete media row: %v", err)
	}
	if err := validateMediaInfo(incInfo); err == nil {
		t.Fatalf("expected validateMediaInfo to reject incomplete media row")
	}
}

func TestPrepareMediaPath_NoCollisionForSameFilename(t *testing.T) {
	t.Chdir(t.TempDir())

	local1, abs1, err := prepareMediaPath("6281246288908@s.whatsapp.net", "MSG1", "image_20261209_081914.jpg")
	if err != nil {
		t.Fatalf("prepareMediaPath 1 failed: %v", err)
	}
	local2, abs2, err := prepareMediaPath("6281246288908@s.whatsapp.net", "MSG2", "image_20261209_081914.jpg")
	if err != nil {
		t.Fatalf("prepareMediaPath 2 failed: %v", err)
	}

	if local1 == local2 || abs1 == abs2 {
		t.Fatalf("expected distinct paths for distinct message IDs, got %q and %q", local1, local2)
	}
	if !strings.HasSuffix(filepath.Base(local1), "_image_20261209_081914.jpg") {
		t.Fatalf("expected original filename preserved at end, got %q", local1)
	}
}

func TestExtractMediaInfo_UnwrapsContainersAndDirectPathFallback(t *testing.T) {
	directPath := "/v/t62.7119-24/wrapped_n.enc?ccb=11-4&oh=01_xyz&oe=695999"
	msg := &waProto.Message{
		EphemeralMessage: &waProto.FutureProofMessage{
			Message: &waProto.Message{
				DocumentWithCaptionMessage: &waProto.FutureProofMessage{
					Message: &waProto.Message{
						DocumentMessage: &waProto.DocumentMessage{
							FileName:      proto.String("contract.pdf"),
							Caption:       proto.String("Please sign"),
							DirectPath:    proto.String(directPath),
							MediaKey:      []byte{1, 2, 3},
							FileSHA256:    []byte{4, 5, 6},
							FileEncSHA256: []byte{7, 8, 9},
							FileLength:    proto.Uint64(9876),
						},
					},
				},
			},
		},
	}

	if gotText := extractTextContent(msg); gotText != "Please sign" {
		t.Fatalf("expected unwrapped caption 'Please sign', got %q", gotText)
	}

	mediaType, filename, rawURL, mediaKey, sha, encSha, length := extractMediaInfo(msg)
	if mediaType != "document" || filename != "contract.pdf" || rawURL != directPath || length != 9876 {
		t.Fatalf("unexpected extracted media info: type=%q file=%q url=%q len=%d", mediaType, filename, rawURL, length)
	}
	if len(mediaKey) != 3 || len(sha) != 3 || len(encSha) != 3 {
		t.Fatalf("expected media keys/hashes to be extracted")
	}
}

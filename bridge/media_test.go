package main

import (
	"context"
	"crypto/sha256"
	"os"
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
			in:   "https://mmg.whatsapp.net/v/t62.7119-24/111111_222222_333333_n.enc?ccb=11-4&oh=01_Q5Aa&oe=695ABC&_nc_sid=5e03e0",
			want: "/v/t62.7119-24/111111_222222_333333_n.enc?ccb=11-4&oh=01_Q5Aa&oe=695ABC&_nc_sid=5e03e0",
		},
		{
			name: "preserves percent-encoded characters in path",
			in:   "https://mmg.whatsapp.net/v/t62.7119-24/foo%2Fbar_n.enc?ccb=11-4&oh=01_abc&oe=695DEF",
			want: "/v/t62.7119-24/foo%2Fbar_n.enc?ccb=11-4&oh=01_abc&oe=695DEF",
		},
		{
			name: "keeps already-relative direct path intact",
			in:   "/o1/v/t24/f2/m233/AQTestToken?ccb=9-4&oh=01_abc&oe=695DEF",
			want: "/o1/v/t24/f2/m233/AQTestToken?ccb=9-4&oh=01_abc&oe=695DEF",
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

func TestGetMediaInfoFromDB_LinkedJIDAndCrossChatIsolation(t *testing.T) {
	store := newTestMessageStore(t)
	ctx := context.Background()

	phoneJID := "12025550101@s.whatsapp.net"
	lidJID := "100000000000001@lid"
	unrelatedJID := "100000000000099@lid"
	ts := time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC)

	if err := store.StoreChat(phoneJID, "Alice", ts); err != nil {
		t.Fatalf("StoreChat failed: %v", err)
	}
	if err := store.StoreContact(lidJID, "12025550101", "Alice"); err != nil {
		t.Fatalf("StoreContact failed: %v", err)
	}
	mediaURL := "https://mmg.whatsapp.net/v/t62.7119-24/doc_n.enc?ccb=11-4&oh=01_abc&oe=695DEF"
	key := make([]byte, 32)
	sha := make([]byte, 32)
	encSha := make([]byte, 32)
	if err := store.StoreMessage("DOC1", phoneJID, "12025550101", "proposal", ts, false, "document", "proposal.pdf", mediaURL, key, sha, encSha, 12345); err != nil {
		t.Fatalf("StoreMessage failed: %v", err)
	}

	// Linked LID resolves to the phone-JID row via contacts mapping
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

	// Unrelated chat MUST NOT receive another chat's attachment
	if _, err := getMediaInfoFromDB(ctx, nil, store, "DOC1", unrelatedJID); err == nil {
		t.Fatalf("expected error for unrelated chat JID %q, got nil", unrelatedJID)
	}

	// NULL/empty columns do not break GetMediaInfo scanning
	if err := store.StoreMessage("INCOMPLETE1", phoneJID, "12025550101", "", ts, false, "image", "img.jpg", "", nil, nil, nil, 0); err != nil {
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

func TestFindVerifiedLegacyMediaPath(t *testing.T) {
	t.Chdir(t.TempDir())

	chatJID := "12025550102@s.whatsapp.net"
	filename := "report.pdf"
	payload := []byte("%PDF-1.4 sample content")
	sum := sha256.Sum256(payload)

	dir := filepath.Join("store", sanitizePath(chatJID))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	legacyFile := filepath.Join(dir, filename)
	if err := os.WriteFile(legacyFile, payload, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	gotPath, ok := findVerifiedLegacyMediaPath(chatJID, filename, sum[:])
	if !ok || !strings.HasSuffix(gotPath, legacyFile) {
		t.Fatalf("expected verified legacy path hit, got ok=%v path=%q", ok, gotPath)
	}

	wrongSum := sha256.Sum256([]byte("different file"))
	if _, ok := findVerifiedLegacyMediaPath(chatJID, filename, wrongSum[:]); ok {
		t.Fatalf("expected legacy path mismatch to return false")
	}
}

func TestPrepareMediaPath_NoCollisionAndLengthCap(t *testing.T) {
	t.Chdir(t.TempDir())

	local1, abs1, err := prepareMediaPath("12025550102@s.whatsapp.net", "MSG1", "image_20261209_081914.jpg")
	if err != nil {
		t.Fatalf("prepareMediaPath 1 failed: %v", err)
	}
	local2, abs2, err := prepareMediaPath("12025550102@s.whatsapp.net", "MSG2", "image_20261209_081914.jpg")
	if err != nil {
		t.Fatalf("prepareMediaPath 2 failed: %v", err)
	}

	if local1 == local2 || abs1 == abs2 {
		t.Fatalf("expected distinct paths for distinct message IDs, got %q and %q", local1, local2)
	}
	if !strings.HasSuffix(filepath.Base(local1), "_image_20261209_081914.jpg") {
		t.Fatalf("expected original filename preserved at end, got %q", local1)
	}

	longName := strings.Repeat("a", 250) + ".pdf"
	localLong, _, err := prepareMediaPath("12025550102@s.whatsapp.net", "3EB01234567890ABCDEF", longName)
	if err != nil {
		t.Fatalf("prepareMediaPath long name failed: %v", err)
	}
	base := filepath.Base(localLong)
	if len(base) > maxFilenameBytes {
		t.Fatalf("expected filename <= %d bytes, got %d", maxFilenameBytes, len(base))
	}
	if !strings.HasSuffix(base, ".pdf") {
		t.Fatalf("expected extension .pdf preserved, got %q", base)
	}
}

func TestExtractMediaInfo_UnwrapsContainersAndPrefersSignedDirectPath(t *testing.T) {
	directPath := "/v/t62.7119-24/wrapped_n.enc?ccb=11-4&oh=01_xyz&oe=695999"
	querylessURL := "https://mmg.whatsapp.net/v/t62.7119-24/wrapped_n.enc"
	msg := &waProto.Message{
		EphemeralMessage: &waProto.FutureProofMessage{
			Message: &waProto.Message{
				DocumentWithCaptionMessage: &waProto.FutureProofMessage{
					Message: &waProto.Message{
						DocumentMessage: &waProto.DocumentMessage{
							FileName:      proto.String("contract.pdf"),
							Caption:       proto.String("Please sign"),
							URL:           proto.String(querylessURL),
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

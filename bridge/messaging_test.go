package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newTestMessageStore(t *testing.T) *MessageStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "messages.db")
	store, err := NewMessageStoreAt(dbPath)
	if err != nil {
		t.Fatalf("NewMessageStoreAt failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestPersistSentMessage_TextAndExistingChat(t *testing.T) {
	store := newTestMessageStore(t)
	ctx := context.Background()

	samLID := types.JID{User: "238770251104327", Server: types.HiddenUserServer}
	ourLID := types.JID{User: "171081935634559", Server: types.HiddenUserServer}

	t1 := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	if err := store.StoreChat(samLID.String(), "Sam", t1); err != nil {
		t.Fatalf("StoreChat failed: %v", err)
	}
	if err := store.StoreMessage("IN1", samLID.String(), samLID.User, "Hey mate", t1, false, "", "", "", nil, nil, nil, 0); err != nil {
		t.Fatalf("StoreMessage failed: %v", err)
	}

	t2 := t1.Add(5 * time.Minute)
	msg := &waProto.Message{Conversation: proto.String("DNS record is live now")}
	resp := whatsmeow.SendResponse{
		ID:        types.MessageID("OUT1"),
		Timestamp: t2,
		Sender:    ourLID,
		Chat:      samLID,
	}

	persistSentMessage(ctx, nil, store, samLID, resp, msg, nil)

	// Existing chat name must be preserved (never overwritten with our own LID)
	if gotName := store.GetChatName(samLID.String()); gotName != "Sam" {
		t.Fatalf("expected chat name 'Sam', got %q", gotName)
	}

	// Sent message must be stored with is_from_me = true and latest timestamp
	msgs, err := store.GetMessages(samLID.String(), 10)
	if err != nil {
		t.Fatalf("GetMessages failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Content != "DNS record is live now" {
		t.Errorf("expected latest content 'DNS record is live now', got %q", msgs[0].Content)
	}
	if !msgs[0].IsFromMe {
		t.Errorf("expected IsFromMe=true, got false")
	}
	if msgs[0].Sender != ourLID.User {
		t.Errorf("expected sender %q, got %q", ourLID.User, msgs[0].Sender)
	}
}

func TestPersistSentMessage_PrefersResolvedLIDAndCreatesChat(t *testing.T) {
	store := newTestMessageStore(t)
	ctx := context.Background()

	recipientPN := types.JID{User: "6281249359917", Server: types.DefaultUserServer}
	resolvedLID := types.JID{User: "238770251104327", Server: types.HiddenUserServer}
	ourLID := types.JID{User: "171081935634559", Server: types.HiddenUserServer}

	ts := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	msg := &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String("Replying to your question"),
		},
	}
	resp := whatsmeow.SendResponse{
		ID:        types.MessageID("OUT2"),
		Timestamp: ts,
		Sender:    ourLID,
		Chat:      resolvedLID,
	}

	persistSentMessage(ctx, nil, store, recipientPN, resp, msg, nil)

	// Chat must be created under resolved LID, with LID user (not our own LID) as fallback name
	if gotName := store.GetChatName(resolvedLID.String()); gotName != resolvedLID.User {
		t.Fatalf("expected fallback chat name %q, got %q", resolvedLID.User, gotName)
	}

	msgs, err := store.GetMessages(resolvedLID.String(), 10)
	if err != nil {
		t.Fatalf("GetMessages failed: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Content != "Replying to your question" || !msgs[0].IsFromMe {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
}

func TestPersistSentMessage_MediaCaptionLocationAndPoll(t *testing.T) {
	store := newTestMessageStore(t)
	ctx := context.Background()

	chatJID := types.JID{User: "238770251104327", Server: types.HiddenUserServer}
	ourLID := types.JID{User: "171081935634559", Server: types.HiddenUserServer}
	baseTime := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	imgMsg := &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			Caption: proto.String("Staging screenshot"),
			URL:     proto.String("https://example.test/img"),
		},
	}
	persistSentMessage(ctx, nil, store, chatJID, whatsmeow.SendResponse{
		ID: "IMG1", Timestamp: baseTime, Sender: ourLID, Chat: chatJID,
	}, imgMsg, nil)

	locMsg := &waProto.Message{
		LocationMessage: &waProto.LocationMessage{
			Name:             proto.String("Office"),
			DegreesLatitude:  proto.Float64(-8.65),
			DegreesLongitude: proto.Float64(115.22),
		},
	}
	persistSentMessage(ctx, nil, store, chatJID, whatsmeow.SendResponse{
		ID: "LOC1", Timestamp: baseTime.Add(time.Minute), Sender: ourLID, Chat: chatJID,
	}, locMsg, nil)

	pollMsg := &waProto.Message{
		PollCreationMessage: &waProto.PollCreationMessage{
			Name: proto.String("Launch day?"),
			Options: []*waProto.PollCreationMessage_Option{
				{OptionName: proto.String("Monday")},
				{OptionName: proto.String("Tuesday")},
			},
		},
	}
	persistSentMessage(ctx, nil, store, chatJID, whatsmeow.SendResponse{
		ID: "POLL1", Timestamp: baseTime.Add(2 * time.Minute), Sender: ourLID, Chat: chatJID,
	}, pollMsg, nil)

	msgs, err := store.GetMessages(chatJID.String(), 10)
	if err != nil {
		t.Fatalf("GetMessages failed: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}
	if msgs[0].Content != "[Poll] Launch day? (Monday, Tuesday)" {
		t.Errorf("unexpected poll content: %q", msgs[0].Content)
	}
	if msgs[1].Content != "[Location] Office (-8.650000, 115.220000)" {
		t.Errorf("unexpected location content: %q", msgs[1].Content)
	}
	if msgs[2].Content != "Staging screenshot" || msgs[2].MediaType != "image" {
		t.Errorf("unexpected image message: content=%q mediaType=%q", msgs[2].Content, msgs[2].MediaType)
	}
}

func TestUpdateMessageContent(t *testing.T) {
	store := newTestMessageStore(t)
	chatLID := "238770251104327@lid"
	chatPN := "6281249359917@s.whatsapp.net"
	ts := time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC)

	if err := store.StoreChat(chatLID, "Sam", ts); err != nil {
		t.Fatalf("StoreChat failed: %v", err)
	}
	if err := store.StoreMessage("EDIT1", chatLID, "171081935634559", "typo text", ts, true, "", "", "", nil, nil, nil, 0); err != nil {
		t.Fatalf("StoreMessage failed: %v", err)
	}

	if err := store.UpdateMessageContent("EDIT1", chatPN, chatLID, "fixed text"); err != nil {
		t.Fatalf("UpdateMessageContent failed: %v", err)
	}

	msgs, err := store.GetMessages(chatLID, 5)
	if err != nil {
		t.Fatalf("GetMessages failed: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Content != "fixed text" {
		t.Fatalf("expected edited content 'fixed text', got %+v", msgs)
	}
}

func TestMessageStore_WALAndConcurrentWrites(t *testing.T) {
	store := newTestMessageStore(t)

	var journalMode string
	if err := store.db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode failed: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*2)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			chatJID := fmt.Sprintf("chat_%d@lid", workerID)
			base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
			for i := 0; i < perWorker; i++ {
				ts := base.Add(time.Duration(i) * time.Second)
				if err := store.StoreChat(chatJID, fmt.Sprintf("User %d", workerID), ts); err != nil {
					errs <- fmt.Errorf("StoreChat worker %d iter %d: %w", workerID, i, err)
					return
				}
				if err := store.StoreMessage(
					fmt.Sprintf("MSG_%d_%d", workerID, i),
					chatJID,
					"171081935634559",
					fmt.Sprintf("hello %d", i),
					ts,
					true,
					"", "", "", nil, nil, nil, 0,
				); err != nil {
					errs <- fmt.Errorf("StoreMessage worker %d iter %d: %w", workerID, i, err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent write failed: %v", err)
	}
}

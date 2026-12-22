package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

type captureLogger struct {
	warns []string
}

func (l *captureLogger) Errorf(_ string, _ ...any) {}
func (l *captureLogger) Infof(_ string, _ ...any)  {}
func (l *captureLogger) Debugf(_ string, _ ...any) {}
func (l *captureLogger) Warnf(msg string, args ...any) {
	l.warns = append(l.warns, fmt.Sprintf(msg, args...))
}
func (l *captureLogger) Sub(_ string) waLog.Logger { return l }

func TestUnwrapMessage_Wrappers(t *testing.T) {
	inner := &waProto.Message{Conversation: proto.String("hello")}

	cases := []struct {
		name string
		msg  *waProto.Message
	}{
		{
			name: "ViewOnceMessageV2Extension",
			msg: &waProto.Message{
				ViewOnceMessageV2Extension: &waProto.FutureProofMessage{Message: inner},
			},
		},
		{
			name: "BotInvokeMessage",
			msg: &waProto.Message{
				BotInvokeMessage: &waProto.FutureProofMessage{Message: inner},
			},
		},
		{
			name: "EditedMessage_with_ProtocolMessage",
			msg: &waProto.Message{
				EditedMessage: &waProto.FutureProofMessage{
					Message: &waProto.Message{
						ProtocolMessage: &waProto.ProtocolMessage{
							Type:          waProto.ProtocolMessage_MESSAGE_EDIT.Enum(),
							EditedMessage: inner,
						},
					},
				},
			},
		},
		{
			name: "DeviceSent_Ephemeral_GroupMentioned_Spoiler_AssociatedChild",
			msg: &waProto.Message{
				DeviceSentMessage: &waProto.DeviceSentMessage{
					Message: &waProto.Message{
						EphemeralMessage: &waProto.FutureProofMessage{
							Message: &waProto.Message{
								GroupMentionedMessage: &waProto.FutureProofMessage{
									Message: &waProto.Message{
										SpoilerMessage: &waProto.FutureProofMessage{
											Message: &waProto.Message{
												AssociatedChildMessage: &waProto.FutureProofMessage{
													Message: inner,
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractTextContent(tc.msg); got != "hello" {
				t.Fatalf("expected 'hello', got %q", got)
			}
		})
	}
}

func TestExtractTemplateMessage_HydratedAndMedia(t *testing.T) {
	mediaKey := []byte{1, 2, 3, 4}
	sha := []byte{5, 6, 7, 8}
	encSha := []byte{9, 10, 11, 12}

	msg := &waProto.Message{
		TemplateMessage: &waProto.TemplateMessage{
			HydratedTemplate: &waProto.TemplateMessage_HydratedFourRowTemplate{
				Title: &waProto.TemplateMessage_HydratedFourRowTemplate_DocumentMessage{
					DocumentMessage: &waProto.DocumentMessage{
						FileName:      proto.String("statement.pdf"),
						DirectPath:    proto.String("/v/t62.7119-24/abc?ccb=11-4&oh=sig&oe=exp"),
						MediaKey:      mediaKey,
						FileSHA256:    sha,
						FileEncSHA256: encSha,
						FileLength:    proto.Uint64(4096),
					},
				},
				HydratedContentText: proto.String("Your monthly contribution invoice is ready."),
				HydratedFooterText:  proto.String("Official Notice"),
				HydratedButtons: []*waProto.HydratedTemplateButton{
					{
						HydratedButton: &waProto.HydratedTemplateButton_QuickReplyButton{
							QuickReplyButton: &waProto.HydratedTemplateButton_HydratedQuickReplyButton{
								DisplayText: proto.String("Confirm"),
							},
						},
					},
					{
						HydratedButton: &waProto.HydratedTemplateButton_UrlButton{
							UrlButton: &waProto.HydratedTemplateButton_HydratedURLButton{
								DisplayText: proto.String("View Portal"),
								URL:         proto.String("https://example.test/portal"),
							},
						},
					},
					{
						HydratedButton: &waProto.HydratedTemplateButton_CallButton{
							CallButton: &waProto.HydratedTemplateButton_HydratedCallButton{
								DisplayText: proto.String("Call Center"),
								PhoneNumber: proto.String("+12025550199"),
							},
						},
					},
				},
			},
		},
	}

	gotText := extractTextContent(msg)
	wantParts := []string{
		"Your monthly contribution invoice is ready.",
		"Official Notice",
		"Buttons: Confirm | View Portal (https://example.test/portal) | Call Center (+12025550199)",
	}
	for _, p := range wantParts {
		if !strings.Contains(gotText, p) {
			t.Errorf("expected template text to contain %q, got %q", p, gotText)
		}
	}

	mediaType, filename, url, gotKey, gotSHA, gotEncSHA, gotLen := extractMediaInfo(msg)
	if mediaType != "document" || filename != "statement.pdf" {
		t.Fatalf("unexpected media: type=%q filename=%q", mediaType, filename)
	}
	if url != "/v/t62.7119-24/abc?ccb=11-4&oh=sig&oe=exp" {
		t.Errorf("unexpected url: %q", url)
	}
	if !bytes.Equal(gotKey, mediaKey) || !bytes.Equal(gotSHA, sha) || !bytes.Equal(gotEncSHA, encSha) || gotLen != 4096 {
		t.Errorf("media crypto metadata mismatch")
	}
}

func TestExtractTemplateMessage_InteractiveAndFourRowFallback(t *testing.T) {
	interactiveTpl := &waProto.Message{
		TemplateMessage: &waProto.TemplateMessage{
			Format: &waProto.TemplateMessage_InteractiveMessageTemplate{
				InteractiveMessageTemplate: &waProto.InteractiveMessage{
					Header: &waProto.InteractiveMessage_Header{
						Title: proto.String("Verification Code"),
						Media: &waProto.InteractiveMessage_Header_ImageMessage{
							ImageMessage: &waProto.ImageMessage{
								DirectPath: proto.String("/v/t62.7118-24/img?oh=1&oe=2"),
								MediaKey:   []byte{7, 8},
							},
						},
					},
					Body:   &waProto.InteractiveMessage_Body{Text: proto.String("Use code 482910 to verify.")},
					Footer: &waProto.InteractiveMessage_Footer{Text: proto.String("Expires in 5 minutes")},
					InteractiveMessage: &waProto.InteractiveMessage_NativeFlowMessage_{
						NativeFlowMessage: &waProto.InteractiveMessage_NativeFlowMessage{
							Buttons: []*waProto.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
								{
									Name:             proto.String("cta_copy"),
									ButtonParamsJSON: proto.String(`{"display_text":"Copy Code","copy_code":"482910"}`),
								},
							},
						},
					},
				},
			},
		},
	}

	got := extractTextContent(interactiveTpl)
	for _, want := range []string{"Verification Code", "Use code 482910 to verify.", "Expires in 5 minutes", "Copy Code (482910)"} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in %q", want, got)
		}
	}
	mt, _, u, mk, _, _, _ := extractMediaInfo(interactiveTpl)
	if mt != "image" || u != "/v/t62.7118-24/img?oh=1&oe=2" || !bytes.Equal(mk, []byte{7, 8}) {
		t.Fatalf("unexpected interactive template media: type=%q url=%q key=%v", mt, u, mk)
	}

	fourRow := &waProto.Message{
		TemplateMessage: &waProto.TemplateMessage{
			Format: &waProto.TemplateMessage_FourRowTemplate_{
				FourRowTemplate: &waProto.TemplateMessage_FourRowTemplate{
					Content: &waProto.HighlyStructuredMessage{
						ElementName: proto.String("payment_reminder"),
						Params:      []string{"INV-100", "2026-12-31"},
					},
				},
			},
		},
	}
	if got := extractTextContent(fourRow); got != "[Template: payment_reminder] INV-100, 2026-12-31" {
		t.Fatalf("unexpected FourRowTemplate text: %q", got)
	}
}

func TestExtractInteractiveButtonsListHSMAndReplies(t *testing.T) {
	t.Run("InteractiveMessage_SingleSelectAndCarousel", func(t *testing.T) {
		msg := &waProto.Message{
			InteractiveMessage: &waProto.InteractiveMessage{
				Header: &waProto.InteractiveMessage_Header{
					Title:    proto.String("Service Menu"),
					Subtitle: proto.String("Choose an option"),
				},
				Body: &waProto.InteractiveMessage_Body{Text: proto.String("How can we help?")},
				InteractiveMessage: &waProto.InteractiveMessage_NativeFlowMessage_{
					NativeFlowMessage: &waProto.InteractiveMessage_NativeFlowMessage{
						Buttons: []*waProto.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
							{
								Name: proto.String("single_select"),
								ButtonParamsJSON: proto.String(
									`{"title":"Open Menu","sections":[{"title":"Billing","rows":[{"title":"Check Balance","description":"Current month"}]}]}`,
								),
							},
						},
					},
				},
			},
		}
		got := extractTextContent(msg)
		for _, want := range []string{"Service Menu", "Choose an option", "How can we help?", "Open Menu", "Billing [Check Balance: Current month]"} {
			if !strings.Contains(got, want) {
				t.Errorf("expected %q in %q", want, got)
			}
		}

		carousel := &waProto.Message{
			InteractiveMessage: &waProto.InteractiveMessage{
				Body: &waProto.InteractiveMessage_Body{Text: proto.String("Featured items")},
				InteractiveMessage: &waProto.InteractiveMessage_CarouselMessage_{
					CarouselMessage: &waProto.InteractiveMessage_CarouselMessage{
						Cards: []*waProto.InteractiveMessage{
							{
								Header: &waProto.InteractiveMessage_Header{
									Title: proto.String("Item A"),
									Media: &waProto.InteractiveMessage_Header_VideoMessage{
										VideoMessage: &waProto.VideoMessage{DirectPath: proto.String("/v/card1?oh=1")},
									},
								},
								Body: &waProto.InteractiveMessage_Body{Text: proto.String("Card body A")},
							},
						},
					},
				},
			},
		}
		if cText := extractTextContent(carousel); !strings.Contains(cText, "Featured items") || !strings.Contains(cText, "Item A") || !strings.Contains(cText, "Card body A") {
			t.Errorf("unexpected carousel text: %q", cText)
		}
		if mt, _, u, _, _, _, _ := extractMediaInfo(carousel); mt != "video" || u != "/v/card1?oh=1" {
			t.Errorf("unexpected carousel media: type=%q url=%q", mt, u)
		}
	})

	t.Run("ButtonsMessage_WithHeaderImage", func(t *testing.T) {
		msg := &waProto.Message{
			ButtonsMessage: &waProto.ButtonsMessage{
				Header: &waProto.ButtonsMessage_ImageMessage{
					ImageMessage: &waProto.ImageMessage{
						DirectPath: proto.String("/v/btn-img?oh=1"),
						MediaKey:   []byte{3, 4},
					},
				},
				ContentText: proto.String("Confirm your delivery address?"),
				FooterText:  proto.String("Order #42"),
				Buttons: []*waProto.ButtonsMessage_Button{
					{ButtonText: &waProto.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Yes")}},
					{ButtonText: &waProto.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Change")}},
				},
			},
		}
		got := extractTextContent(msg)
		for _, want := range []string{"Confirm your delivery address?", "Order #42", "Buttons: Yes | Change"} {
			if !strings.Contains(got, want) {
				t.Errorf("expected %q in %q", want, got)
			}
		}
		if mt, _, u, _, _, _, _ := extractMediaInfo(msg); mt != "image" || u != "/v/btn-img?oh=1" {
			t.Errorf("unexpected ButtonsMessage media: type=%q url=%q", mt, u)
		}
	})

	t.Run("ListMessage", func(t *testing.T) {
		msg := &waProto.Message{
			ListMessage: &waProto.ListMessage{
				Title:       proto.String("Support Topics"),
				Description: proto.String("Pick a topic below"),
				ButtonText:  proto.String("Select"),
				FooterText:  proto.String("24/7 Desk"),
				Sections: []*waProto.ListMessage_Section{
					{
						Title: proto.String("Account"),
						Rows: []*waProto.ListMessage_Row{
							{Title: proto.String("Status"), Description: proto.String("Check claim status")},
							{Title: proto.String("Documents")},
						},
					},
				},
			},
		}
		got := extractTextContent(msg)
		for _, want := range []string{"Support Topics", "Pick a topic below", "Account:", "- Status - Check claim status", "- Documents", "24/7 Desk", "Buttons: Select"} {
			if !strings.Contains(got, want) {
				t.Errorf("expected %q in %q", want, got)
			}
		}
	})

	t.Run("HighlyStructuredMessage_HydratedAndFallback", func(t *testing.T) {
		hydrated := &waProto.Message{
			HighlyStructuredMessage: &waProto.HighlyStructuredMessage{
				HydratedHsm: &waProto.TemplateMessage{
					HydratedTemplate: &waProto.TemplateMessage_HydratedFourRowTemplate{
						Title: &waProto.TemplateMessage_HydratedFourRowTemplate_DocumentMessage{
							DocumentMessage: &waProto.DocumentMessage{
								FileName:   proto.String("receipt.pdf"),
								DirectPath: proto.String("/v/hsm-doc?oh=1"),
							},
						},
						HydratedContentText: proto.String("Payment received."),
					},
				},
			},
		}
		if got := extractTextContent(hydrated); got != "Payment received." {
			t.Errorf("unexpected hydrated HSM text: %q", got)
		}
		if mt, fn, _, _, _, _, _ := extractMediaInfo(hydrated); mt != "document" || fn != "receipt.pdf" {
			t.Errorf("unexpected hydrated HSM media: type=%q filename=%q", mt, fn)
		}

		fallback := &waProto.Message{
			HighlyStructuredMessage: &waProto.HighlyStructuredMessage{
				ElementName: proto.String("invoice_due"),
				LocalizableParams: []*waProto.HighlyStructuredMessage_HSMLocalizableParameter{
					{Default: proto.String("Acme Corp")},
					{
						ParamOneof: &waProto.HighlyStructuredMessage_HSMLocalizableParameter_Currency{
							Currency: &waProto.HighlyStructuredMessage_HSMLocalizableParameter_HSMCurrency{
								CurrencyCode: proto.String("USD"),
								Amount1000:   proto.Int64(250000),
							},
						},
					},
				},
			},
		}
		if got := extractTextContent(fallback); got != "[Template: invoice_due] Acme Corp, USD 250.00" {
			t.Errorf("unexpected fallback HSM text: %q", got)
		}
	})

	t.Run("BusinessReplyMessages", func(t *testing.T) {
		if got := extractTextContent(&waProto.Message{
			TemplateButtonReplyMessage: &waProto.TemplateButtonReplyMessage{SelectedDisplayText: proto.String("Confirm")},
		}); got != "Confirm" {
			t.Errorf("unexpected TemplateButtonReplyMessage: %q", got)
		}
		if got := extractTextContent(&waProto.Message{
			ButtonsResponseMessage: &waProto.ButtonsResponseMessage{
				Response: &waProto.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Yes"},
			},
		}); got != "Yes" {
			t.Errorf("unexpected ButtonsResponseMessage: %q", got)
		}
		if got := extractTextContent(&waProto.Message{
			ListResponseMessage: &waProto.ListResponseMessage{Title: proto.String("Status"), Description: proto.String("Check claim")},
		}); got != "Status - Check claim" {
			t.Errorf("unexpected ListResponseMessage: %q", got)
		}
		if got := extractTextContent(&waProto.Message{
			InteractiveResponseMessage: &waProto.InteractiveResponseMessage{
				Body: &waProto.InteractiveResponseMessage_Body{Text: proto.String("Submitted form")},
			},
		}); got != "Submitted form" {
			t.Errorf("unexpected InteractiveResponseMessage: %q", got)
		}
	})

	t.Run("ContactMessages", func(t *testing.T) {
		contact := &waProto.Message{
			ContactMessage: &waProto.ContactMessage{
				DisplayName: proto.String("Alice Example"),
				Vcard:       proto.String("BEGIN:VCARD\nVERSION:3.0\nFN:Alice Example\nTEL;type=CELL;waid=12025550101:+1 202-555-0101\nEND:VCARD"),
			},
		}
		if got := extractTextContent(contact); got != "[Contact] Alice Example (+1 202-555-0101)" {
			t.Errorf("unexpected ContactMessage: %q", got)
		}

		contacts := &waProto.Message{
			ContactsArrayMessage: &waProto.ContactsArrayMessage{
				DisplayName: proto.String("Team"),
				Contacts: []*waProto.ContactMessage{
					{DisplayName: proto.String("Alice"), Vcard: proto.String("TEL:+12025550101")},
					{DisplayName: proto.String("Bob")},
				},
			},
		}
		if got := extractTextContent(contacts); got != "[Contacts] Alice (+12025550101); Bob" {
			t.Errorf("unexpected ContactsArrayMessage: %q", got)
		}
	})
}

func TestHandleMessageAndHistorySync_BusinessMessagesAndUnsupportedLogging(t *testing.T) {
	msgStore := newTestMessageStore(t)
	ctx := context.Background()
	log := &captureLogger{}

	ownJID := types.JID{User: "12025550199", Server: types.DefaultUserServer}
	client := &whatsmeow.Client{Store: &store.Device{ID: &ownJID}}
	bizChat := types.JID{User: "100000000000055", Server: types.HiddenUserServer}
	ts := time.Date(2026, 12, 22, 9, 14, 0, 0, time.UTC)

	// 1. Live handleMessage stores wrapped Business TemplateMessage + document header
	liveMsg := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: bizChat, Sender: bizChat},
			ID:            "BIZ_LIVE_1",
			Timestamp:     ts,
		},
		Message: &waProto.Message{
			ViewOnceMessageV2Extension: &waProto.FutureProofMessage{
				Message: &waProto.Message{
					TemplateMessage: &waProto.TemplateMessage{
						HydratedTemplate: &waProto.TemplateMessage_HydratedFourRowTemplate{
							Title: &waProto.TemplateMessage_HydratedFourRowTemplate_DocumentMessage{
								DocumentMessage: &waProto.DocumentMessage{
									FileName:   proto.String("notice.pdf"),
									DirectPath: proto.String("/v/t62.7119-24/notice?oh=1&oe=2"),
									MediaKey:   []byte{1, 2, 3},
								},
							},
							HydratedContentText: proto.String("Official agency notice"),
						},
					},
				},
			},
		},
	}
	handleMessage(ctx, client, msgStore, liveMsg, log)

	// 2. Live protocol/reaction messages are ignored silently without warnings
	handleMessage(ctx, client, msgStore, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: bizChat, Sender: bizChat},
			ID:            "PROTO_1",
			Timestamp:     ts.Add(time.Second),
		},
		Message: &waProto.Message{
			ProtocolMessage: &waProto.ProtocolMessage{
				Type: waProto.ProtocolMessage_EPHEMERAL_SETTING.Enum(),
			},
			MessageContextInfo: &waProto.MessageContextInfo{},
		},
	}, log)
	handleMessage(ctx, client, msgStore, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: bizChat, Sender: bizChat},
			ID:            "REACT_1",
			Timestamp:     ts.Add(2 * time.Second),
		},
		Message: &waProto.Message{
			ReactionMessage: &waProto.ReactionMessage{Text: proto.String("ok")},
		},
	}, log)
	handleMessage(ctx, client, msgStore, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: bizChat, Sender: bizChat},
			ID:            "ALBUM_PLACEHOLDER_1",
			Timestamp:     ts.Add(2 * time.Second),
		},
		Message: &waProto.Message{
			PlaceholderMessage: &waE2E.PlaceholderMessage{},
			AlbumMessage:       &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(2)},
		},
	}, log)

	if len(log.warns) != 0 {
		t.Fatalf("expected no warnings for supported/protocol messages, got %v", log.warns)
	}

	// 3. Unsupported non-protocol message logs field name only, never content
	handleMessage(ctx, client, msgStore, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: bizChat, Sender: bizChat},
			ID:            "UNSUP_LIVE_1",
			Timestamp:     ts.Add(3 * time.Second),
		},
		Message: &waProto.Message{
			OrderMessage: &waProto.OrderMessage{
				OrderTitle: proto.String("SENSITIVE_SECRET_ORDER_TEXT"),
			},
		},
	}, log)

	if len(log.warns) != 1 {
		t.Fatalf("expected 1 warning for unsupported live message, got %v", log.warns)
	}
	if !strings.Contains(log.warns[0], "orderMessage") || !strings.Contains(log.warns[0], "UNSUP_LIVE_1") {
		t.Errorf("warning missing field name or msgID: %q", log.warns[0])
	}
	if strings.Contains(log.warns[0], "SENSITIVE_SECRET_ORDER_TEXT") {
		t.Errorf("warning leaked private message content: %q", log.warns[0])
	}

	// 4. handleHistorySync stores InteractiveMessage and warns on unsupported non-protocol message
	histTs := uint64(ts.Add(time.Minute).Unix())
	histSync := &events.HistorySync{
		Data: &waHistorySync.HistorySync{
			SyncType: waHistorySync.HistorySync_RECENT.Enum(),
			Conversations: []*waHistorySync.Conversation{
				{
					ID: proto.String(bizChat.String()),
					Messages: []*waHistorySync.HistorySyncMsg{
						{
							Message: &waWeb.WebMessageInfo{
								Key: &waCommon.MessageKey{
									RemoteJID: proto.String(bizChat.String()),
									FromMe:    proto.Bool(false),
									ID:        proto.String("BIZ_HIST_1"),
								},
								MessageTimestamp: proto.Uint64(histTs),
								Message: &waProto.Message{
									InteractiveMessage: &waProto.InteractiveMessage{
										Body: &waProto.InteractiveMessage_Body{Text: proto.String("Synced business alert")},
									},
								},
							},
						},
						{
							Message: &waWeb.WebMessageInfo{
								Key: &waCommon.MessageKey{
									RemoteJID: proto.String(bizChat.String()),
									FromMe:    proto.Bool(false),
									ID:        proto.String("UNSUP_HIST_1"),
								},
								MessageTimestamp: proto.Uint64(histTs - 10),
								Message: &waProto.Message{
									InvoiceMessage: &waProto.InvoiceMessage{
										Note: proto.String("PRIVATE_INVOICE_SECRET"),
									},
								},
							},
						},
					},
				},
			},
		},
	}
	handleHistorySync(ctx, client, msgStore, histSync, log)

	msgs, err := msgStore.GetMessages(bizChat.String(), 10)
	if err != nil {
		t.Fatalf("GetMessages failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 stored business messages (live + history), got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Content != "Synced business alert" {
		t.Errorf("unexpected history message content: %q", msgs[0].Content)
	}
	if msgs[1].Content != "Official agency notice" || msgs[1].MediaType != "document" || msgs[1].Filename != "notice.pdf" {
		t.Errorf("unexpected live message: %+v", msgs[1])
	}

	if len(log.warns) != 2 {
		t.Fatalf("expected 2 total warnings (live + history), got %v", log.warns)
	}
	if !strings.Contains(log.warns[1], "invoiceMessage") || !strings.Contains(log.warns[1], "history_sync") {
		t.Errorf("unexpected history warning: %q", log.warns[1])
	}
	if strings.Contains(log.warns[1], "PRIVATE_INVOICE_SECRET") {
		t.Errorf("history warning leaked private message content: %q", log.warns[1])
	}
}

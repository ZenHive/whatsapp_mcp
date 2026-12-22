package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// unwrapMessage unwraps WhatsApp container messages (device-sent, ephemeral, view-once,
// document-with-caption, bot-invoke, edited, group-mentioned, spoiler, associated-child)
// so text and media extractors see the inner payload.
func unwrapMessage(msg *waProto.Message) *waProto.Message {
	for range 8 {
		if msg == nil {
			return nil
		}
		switch {
		case msg.GetDeviceSentMessage().GetMessage() != nil:
			msg = msg.GetDeviceSentMessage().GetMessage()
		case msg.GetBotInvokeMessage().GetMessage() != nil:
			msg = msg.GetBotInvokeMessage().GetMessage()
		case msg.GetEphemeralMessage().GetMessage() != nil:
			msg = msg.GetEphemeralMessage().GetMessage()
		case msg.GetViewOnceMessage().GetMessage() != nil:
			msg = msg.GetViewOnceMessage().GetMessage()
		case msg.GetViewOnceMessageV2().GetMessage() != nil:
			msg = msg.GetViewOnceMessageV2().GetMessage()
		case msg.GetViewOnceMessageV2Extension().GetMessage() != nil:
			msg = msg.GetViewOnceMessageV2Extension().GetMessage()
		case msg.GetSpoilerMessage().GetMessage() != nil:
			msg = msg.GetSpoilerMessage().GetMessage()
		case msg.GetGroupMentionedMessage().GetMessage() != nil:
			msg = msg.GetGroupMentionedMessage().GetMessage()
		case msg.GetDocumentWithCaptionMessage().GetMessage() != nil:
			msg = msg.GetDocumentWithCaptionMessage().GetMessage()
		case msg.GetEditedMessage().GetMessage() != nil:
			msg = msg.GetEditedMessage().GetMessage()
		case msg.GetAssociatedChildMessage().GetMessage() != nil:
			msg = msg.GetAssociatedChildMessage().GetMessage()
		case msg.GetProtocolMessage().GetType() == waProto.ProtocolMessage_MESSAGE_EDIT && msg.GetProtocolMessage().GetEditedMessage() != nil:
			msg = msg.GetProtocolMessage().GetEditedMessage()
		default:
			return msg
		}
	}
	return msg
}

// preferredMediaPath chooses the download path/URL to store, preferring DirectPath
// (the canonical field whatsmeow.Download uses) especially when it carries signed auth query params.
func preferredMediaPath(directPath, rawURL string) string {
	directHasQuery := strings.Contains(directPath, "?")
	urlHasQuery := strings.Contains(rawURL, "?")
	switch {
	case directPath != "" && directHasQuery:
		return directPath
	case rawURL != "" && urlHasQuery:
		return rawURL
	case directPath != "":
		return directPath
	default:
		return rawURL
	}
}

// extractTextContent extracts text content (including captions, locations, and polls) from a WhatsApp message
func extractTextContent(msg *waProto.Message) string {
	msg = unwrapMessage(msg)
	if msg == nil {
		return ""
	}

	if text := msg.GetConversation(); text != "" {
		return text
	}
	if extendedText := msg.GetExtendedTextMessage(); extendedText != nil {
		return extendedText.GetText()
	}
	if img := msg.GetImageMessage(); img != nil {
		if caption := img.GetCaption(); caption != "" {
			return caption
		}
	}
	if vid := msg.GetVideoMessage(); vid != nil {
		if caption := vid.GetCaption(); caption != "" {
			return caption
		}
	}
	if doc := msg.GetDocumentMessage(); doc != nil {
		if caption := doc.GetCaption(); caption != "" {
			return caption
		}
	}
	if loc := msg.GetLocationMessage(); loc != nil {
		return formatLocation(loc)
	}
	poll := msg.GetPollCreationMessage()
	if poll == nil {
		poll = msg.GetPollCreationMessageV3()
	}
	if poll != nil {
		opts := make([]string, 0, len(poll.GetOptions()))
		for _, o := range poll.GetOptions() {
			if name := o.GetOptionName(); name != "" {
				opts = append(opts, name)
			}
		}
		if len(opts) > 0 {
			return fmt.Sprintf("[Poll] %s (%s)", poll.GetName(), strings.Join(opts, ", "))
		}
		return fmt.Sprintf("[Poll] %s", poll.GetName())
	}
	if tpl := msg.GetTemplateMessage(); tpl != nil {
		return extractTemplateText(tpl)
	}
	if im := msg.GetInteractiveMessage(); im != nil {
		return extractInteractiveText(im, 0)
	}
	if bm := msg.GetButtonsMessage(); bm != nil {
		return extractButtonsText(bm)
	}
	if lm := msg.GetListMessage(); lm != nil {
		return extractListText(lm)
	}
	if hsm := msg.GetHighlyStructuredMessage(); hsm != nil {
		return extractHSMText(hsm)
	}
	if r := msg.GetTemplateButtonReplyMessage(); r != nil {
		return firstNonEmpty(r.GetSelectedDisplayText(), r.GetSelectedID())
	}
	if r := msg.GetButtonsResponseMessage(); r != nil {
		return firstNonEmpty(r.GetSelectedDisplayText(), r.GetSelectedButtonID())
	}
	if r := msg.GetListResponseMessage(); r != nil {
		return joinNonEmpty(" - ", firstNonEmpty(r.GetTitle(), r.GetSingleSelectReply().GetSelectedRowID()), r.GetDescription())
	}
	if r := msg.GetInteractiveResponseMessage(); r != nil {
		return firstNonEmpty(
			r.GetBody().GetText(),
			extractNativeFlowButtonText(r.GetNativeFlowResponseMessage().GetName(), r.GetNativeFlowResponseMessage().GetParamsJSON()),
		)
	}
	if cm := msg.GetContactMessage(); cm != nil {
		return formatContact(cm)
	}
	if cam := msg.GetContactsArrayMessage(); cam != nil {
		return formatContactsArray(cam)
	}

	return ""
}

// persistSentMessage stores a message sent by this bridge client in the local SQLite database.
// WhatsApp does not echo a client's own sent messages back as events.Message, so without
// persisting on send, MCP-sent messages are invisible to read tools.
func persistSentMessage(ctx context.Context, client *whatsmeow.Client, messageStore *MessageStore, recipientJID types.JID, resp whatsmeow.SendResponse, msg *waProto.Message, logger waLog.Logger) {
	if messageStore == nil || msg == nil {
		return
	}

	chatJID := resp.Chat
	if chatJID.IsEmpty() {
		chatJID = recipientJID
	}
	chatJIDStr := chatJID.String()

	msgID := string(resp.ID)
	if msgID == "" {
		return
	}

	sender := resp.Sender.User
	if sender == "" && client != nil && client.Store != nil {
		if chatJID.Server == types.HiddenUserServer && !client.Store.LID.IsEmpty() {
			sender = client.Store.LID.User
		} else if client.Store.ID != nil {
			sender = client.Store.ID.User
		}
	}

	timestamp := resp.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	timestamp = timestamp.UTC()

	content := extractTextContent(msg)
	mediaType, filename, url, mediaKey, fileSHA256, fileEncSHA256, fileLength := extractMediaInfo(msg)
	if content == "" && mediaType == "" {
		return
	}

	name := GetChatName(ctx, client, messageStore, chatJID, chatJIDStr, nil, "", logger)

	// Bound SQLite persistence latency so a busy DB never blows the caller's HTTP timeout after send succeeded
	persistCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// If we sent to a phone JID and WhatsApp returned a LID chat, record the LID->phone link in contacts
	if chatJID.Server == types.HiddenUserServer && recipientJID.Server == types.DefaultUserServer && recipientJID.User != "" {
		if err := messageStore.StoreContactContext(persistCtx, chatJIDStr, recipientJID.User, name); err != nil && logger != nil {
			logger.Warnf("Failed to store LID contact mapping for %s: %v", chatJIDStr, err)
		}
	}

	if err := messageStore.StoreChatContext(persistCtx, chatJIDStr, name, timestamp); err != nil && logger != nil {
		logger.Warnf("Failed to store chat for sent message: %v", err)
	}

	err := messageStore.StoreMessageContext(
		persistCtx,
		msgID,
		chatJIDStr,
		sender,
		content,
		timestamp,
		true,
		mediaType,
		filename,
		url,
		mediaKey,
		fileSHA256,
		fileEncSHA256,
		fileLength,
	)
	if err != nil && logger != nil {
		logger.Warnf("Failed to store sent message %s: %v", msgID, err)
	}
}

// sendWhatsAppMessage sends a WhatsApp message to the specified recipient and persists it locally
func sendWhatsAppMessage(ctx context.Context, client *whatsmeow.Client, messageStore *MessageStore, recipient string, message string, mediaPath string, logger waLog.Logger) (bool, string) {
	if !client.IsConnected() {
		return false, "Not connected to WhatsApp"
	}

	recipientJID, err := parseRecipientJID(recipient)
	if err != nil {
		return false, fmt.Sprintf("Error parsing JID: %v", err)
	}

	var msg *waProto.Message
	if mediaPath != "" {
		msg, err = buildMediaMessage(ctx, client, mediaPath, message, logger)
		if err != nil {
			return false, err.Error()
		}
	} else {
		msg = &waProto.Message{
			Conversation: proto.String(message),
		}
	}

	resp, err := client.SendMessage(ctx, recipientJID, msg)
	if err != nil {
		return false, fmt.Sprintf("Error sending message: %v", err)
	}

	persistSentMessage(ctx, client, messageStore, recipientJID, resp, msg, logger)

	return true, fmt.Sprintf("Message sent to %s", recipient)
}

// buildMediaMessage creates a media message from a file path
func buildMediaMessage(ctx context.Context, client *whatsmeow.Client, mediaPath string, caption string, logger waLog.Logger) (*waProto.Message, error) {
	mediaData, err := os.ReadFile(mediaPath)
	if err != nil {
		return nil, fmt.Errorf("error reading media file: %v", err)
	}

	fileExt := extractFileExtension(mediaPath)
	mediaType, mimeType := getMediaTypeFromExtension(fileExt)

	resp, err := client.Upload(ctx, mediaData, mediaType)
	if err != nil {
		return nil, fmt.Errorf("error uploading media: %v", err)
	}

	logger.Infof("Media uploaded: %s (%d bytes)", mimeType, len(mediaData))

	return createMediaProtoMessage(mediaType, mimeType, mediaPath, caption, mediaData, &resp, logger)
}

// getMediaTypeFromExtension returns the WhatsApp media type and MIME type for a file extension
func getMediaTypeFromExtension(ext string) (whatsmeow.MediaType, string) {
	mimeType, found := MimeTypes[ext]
	if !found {
		return whatsmeow.MediaDocument, DefaultMimeType
	}

	switch ext {
	case "jpg", "jpeg", "png", "gif", "webp":
		return whatsmeow.MediaImage, mimeType
	case "ogg":
		return whatsmeow.MediaAudio, mimeType
	case "mp4", "avi", "mov":
		return whatsmeow.MediaVideo, mimeType
	default:
		return whatsmeow.MediaDocument, mimeType
	}
}

// createMediaProtoMessage creates the appropriate protobuf message for the media type
func createMediaProtoMessage(mediaType whatsmeow.MediaType, mimeType string, mediaPath string, caption string, mediaData []byte, resp *whatsmeow.UploadResponse, logger waLog.Logger) (*waProto.Message, error) {
	msg := &waProto.Message{}

	switch mediaType {
	case whatsmeow.MediaImage:
		msg.ImageMessage = &waProto.ImageMessage{
			Caption:       proto.String(caption),
			Mimetype:      proto.String(mimeType),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}

	case whatsmeow.MediaAudio:
		audioMsg, err := buildAudioMessage(mimeType, mediaData, resp, logger)
		if err != nil {
			return nil, err
		}
		msg.AudioMessage = audioMsg

	case whatsmeow.MediaVideo:
		msg.VideoMessage = &waProto.VideoMessage{
			Caption:       proto.String(caption),
			Mimetype:      proto.String(mimeType),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}

	case whatsmeow.MediaDocument:
		filename := extractFilename(mediaPath)
		msg.DocumentMessage = &waProto.DocumentMessage{
			Title:         proto.String(filename),
			FileName:      proto.String(filename),
			Caption:       proto.String(caption),
			Mimetype:      proto.String(mimeType),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}
	}

	return msg, nil
}

// buildAudioMessage creates an audio message with duration and waveform analysis
func buildAudioMessage(mimeType string, mediaData []byte, resp *whatsmeow.UploadResponse, logger waLog.Logger) (*waProto.AudioMessage, error) {
	var seconds uint32 = DefaultAudioDurationFallbackSeconds
	var waveform []byte

	if strings.Contains(mimeType, "ogg") {
		analyzedSeconds, analyzedWaveform, err := analyzeOggOpus(mediaData)
		if err != nil {
			return nil, fmt.Errorf("failed to analyze Ogg Opus file: %v", err)
		}
		seconds = analyzedSeconds
		waveform = analyzedWaveform
	} else {
		logger.Infof("Not an Ogg Opus file: %s", mimeType)
	}

	return &waProto.AudioMessage{
		Mimetype:      proto.String(mimeType),
		URL:           &resp.URL,
		DirectPath:    &resp.DirectPath,
		MediaKey:      resp.MediaKey,
		FileEncSHA256: resp.FileEncSHA256,
		FileSHA256:    resp.FileSHA256,
		FileLength:    &resp.FileLength,
		Seconds:       proto.Uint32(seconds),
		PTT:           proto.Bool(true),
		Waveform:      waveform,
	}, nil
}

// extractFilename extracts the filename from a path
func extractFilename(path string) string {
	lastSlash := strings.LastIndex(path, "/")
	if lastSlash >= 0 && lastSlash < len(path)-1 {
		return path[lastSlash+1:]
	}
	return path
}

// extractMediaInfo extracts media information from a WhatsApp message
func extractMediaInfo(msg *waProto.Message) (mediaType string, filename string, url string, mediaKey []byte, fileSHA256 []byte, fileEncSHA256 []byte, fileLength uint64) {
	msg = unwrapMessage(msg)
	if msg == nil {
		return "", "", "", nil, nil, nil, 0
	}

	timestamp := time.Now().Format("20060102_150405")

	if mt, fn, u, mk, s, es, fl := extractMediaFromParts(
		msg.GetImageMessage(),
		msg.GetVideoMessage(),
		msg.GetAudioMessage(),
		msg.GetDocumentMessage(),
		timestamp,
	); mt != "" {
		return mt, fn, u, mk, s, es, fl
	}
	if tpl := msg.GetTemplateMessage(); tpl != nil {
		return extractTemplateMedia(tpl, timestamp)
	}
	if im := msg.GetInteractiveMessage(); im != nil {
		return extractInteractiveMedia(im, timestamp, 0)
	}
	if bm := msg.GetButtonsMessage(); bm != nil {
		return extractMediaFromParts(bm.GetImageMessage(), bm.GetVideoMessage(), nil, bm.GetDocumentMessage(), timestamp)
	}
	if hsm := msg.GetHighlyStructuredMessage(); hsm != nil {
		return extractTemplateMedia(hsm.GetHydratedHsm(), timestamp)
	}

	return "", "", "", nil, nil, nil, 0
}

// extractFileExtension extracts and lowercases the file extension from a path.
// Returns empty string if no extension is found.
func extractFileExtension(path string) string {
	ext := filepath.Ext(path)
	if ext == "" {
		return ""
	}
	// filepath.Ext returns ".ext", we need "ext"
	return strings.ToLower(ext[1:])
}

// buildReactionMessage creates a reaction message for a given message
func buildReactionMessage(chatJID string, messageID string, senderJID types.JID, clientUserID string, emoji string) *waProto.Message {
	return &waProto.Message{
		ReactionMessage: &waProto.ReactionMessage{
			Key: &waProto.MessageKey{
				RemoteJID:   proto.String(chatJID),
				FromMe:      proto.Bool(senderJID.User == clientUserID),
				ID:          proto.String(messageID),
				Participant: proto.String(senderJID.String()),
			},
			Text:              proto.String(emoji),
			SenderTimestampMS: proto.Int64(time.Now().UnixMilli()),
		},
	}
}

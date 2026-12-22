package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ignoredEmptyMessageFields lists protocol, control, and metadata fields on waProto.Message
// that legitimately carry neither user-visible text nor media and should not trigger warnings.
var ignoredEmptyMessageFields = map[string]bool{
	"messageContextInfo":                         true,
	"protocolMessage":                            true,
	"senderKeyDistributionMessage":               true,
	"fastRatchetKeySenderKeyDistributionMessage": true,
	"reactionMessage":                            true,
	"encReactionMessage":                         true,
	"pollUpdateMessage":                          true,
	"keepInChatMessage":                          true,
	"pinInChatMessage":                           true,
	"stickerSyncRmrMessage":                      true,
	"placeholderMessage":                         true,
	"albumMessage":                               true,
}

// unsupportedMessageFields returns sorted proto field names for populated non-protocol fields
// on an unwrapped message without inspecting or exposing any field values.
func unsupportedMessageFields(msg *waProto.Message) []string {
	unwrapped := unwrapMessage(msg)
	if unwrapped == nil {
		return nil
	}
	var fields []string
	unwrapped.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		name := string(fd.Name())
		if !ignoredEmptyMessageFields[name] {
			fields = append(fields, name)
		}
		return true
	})
	sort.Strings(fields)
	return fields
}

func logUnsupportedMessage(logger waLog.Logger, source, msgID string, msg *waProto.Message) {
	if logger == nil {
		return
	}
	fields := unsupportedMessageFields(msg)
	if len(fields) == 0 {
		return
	}
	logger.Warnf("Dropped unsupported %s message %s with empty text/media (fields: %s)", source, msgID, strings.Join(fields, ", "))
}

func formatContact(cm *waProto.ContactMessage) string {
	if cm == nil {
		return ""
	}
	name := strings.TrimSpace(cm.GetDisplayName())
	var phones []string
	for _, line := range strings.Split(cm.GetVcard(), "\n") {
		line = strings.TrimSpace(line)
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "TEL") {
			if idx := strings.Index(line, ":"); idx >= 0 {
				if num := strings.TrimSpace(line[idx+1:]); num != "" {
					phones = append(phones, num)
				}
			}
		}
	}
	detail := strings.Join(phones, ", ")
	if formatted := formatLabelDetail(name, detail); formatted != "" {
		return "[Contact] " + formatted
	}
	return ""
}

func formatContactsArray(cam *waProto.ContactsArrayMessage) string {
	if cam == nil {
		return ""
	}
	items := make([]string, 0, len(cam.GetContacts()))
	for _, c := range cam.GetContacts() {
		if formatted := strings.TrimPrefix(formatContact(c), "[Contact] "); formatted != "" {
			items = append(items, formatted)
		}
	}
	if len(items) > 0 {
		return "[Contacts] " + strings.Join(items, "; ")
	}
	if name := strings.TrimSpace(cam.GetDisplayName()); name != "" {
		return "[Contacts] " + name
	}
	return ""
}

func formatLocation(loc *waProto.LocationMessage) string {
	if loc == nil {
		return ""
	}
	label := loc.GetName()
	if addr := loc.GetAddress(); addr != "" {
		if label != "" {
			label += ", " + addr
		} else {
			label = addr
		}
	}
	if label != "" {
		return fmt.Sprintf("[Location] %s (%.6f, %.6f)", label, loc.GetDegreesLatitude(), loc.GetDegreesLongitude())
	}
	return fmt.Sprintf("[Location] %.6f, %.6f", loc.GetDegreesLatitude(), loc.GetDegreesLongitude())
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func joinNonEmpty(sep string, parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == trimmed {
			continue
		}
		out = append(out, trimmed)
	}
	return strings.Join(out, sep)
}

func formatLabelDetail(label, detail string) string {
	label = strings.TrimSpace(label)
	detail = strings.TrimSpace(detail)
	switch {
	case label != "" && detail != "" && detail != label:
		return fmt.Sprintf("%s (%s)", label, detail)
	case label != "":
		return label
	default:
		return detail
	}
}

func formatButtonsLine(buttons []string) string {
	cleaned := make([]string, 0, len(buttons))
	for _, b := range buttons {
		if trimmed := strings.TrimSpace(b); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return "Buttons: " + strings.Join(cleaned, " | ")
}

func extractMediaCaption(img *waProto.ImageMessage, vid *waProto.VideoMessage, doc *waProto.DocumentMessage) string {
	if img != nil {
		if c := img.GetCaption(); c != "" {
			return c
		}
	}
	if vid != nil {
		if c := vid.GetCaption(); c != "" {
			return c
		}
	}
	if doc != nil {
		if c := doc.GetCaption(); c != "" {
			return c
		}
	}
	return ""
}

func extractProductText(pm *waProto.ProductMessage) string {
	if pm == nil {
		return ""
	}
	var title, desc string
	if prod := pm.GetProduct(); prod != nil {
		title = prod.GetTitle()
		desc = prod.GetDescription()
	}
	return joinNonEmpty("\n", title, desc, pm.GetBody(), pm.GetFooter())
}

func extractTemplateText(tpl *waProto.TemplateMessage) string {
	if tpl == nil {
		return ""
	}
	if im := tpl.GetInteractiveMessageTemplate(); im != nil {
		if text := extractInteractiveText(im, 0); text != "" {
			return text
		}
	}
	if ht := tpl.GetHydratedTemplate(); ht != nil {
		if text := extractHydratedFourRowText(ht); text != "" {
			return text
		}
	}
	if ht := tpl.GetHydratedFourRowTemplate(); ht != nil {
		if text := extractHydratedFourRowText(ht); text != "" {
			return text
		}
	}
	if ft := tpl.GetFourRowTemplate(); ft != nil {
		return extractFourRowText(ft)
	}
	return ""
}

func extractHydratedFourRowText(ht *waProto.TemplateMessage_HydratedFourRowTemplate) string {
	if ht == nil {
		return ""
	}
	title := firstNonEmpty(
		ht.GetHydratedTitleText(),
		formatLocation(ht.GetLocationMessage()),
		extractMediaCaption(ht.GetImageMessage(), ht.GetVideoMessage(), ht.GetDocumentMessage()),
	)
	buttons := make([]string, 0, len(ht.GetHydratedButtons()))
	for _, b := range ht.GetHydratedButtons() {
		switch {
		case b.GetQuickReplyButton() != nil:
			buttons = append(buttons, b.GetQuickReplyButton().GetDisplayText())
		case b.GetUrlButton() != nil:
			u := b.GetUrlButton()
			buttons = append(buttons, formatLabelDetail(u.GetDisplayText(), u.GetURL()))
		case b.GetCallButton() != nil:
			c := b.GetCallButton()
			buttons = append(buttons, formatLabelDetail(c.GetDisplayText(), c.GetPhoneNumber()))
		}
	}
	return joinNonEmpty("\n", title, ht.GetHydratedContentText(), ht.GetHydratedFooterText(), formatButtonsLine(buttons))
}

func extractFourRowText(ft *waProto.TemplateMessage_FourRowTemplate) string {
	if ft == nil {
		return ""
	}
	title := firstNonEmpty(
		extractHSMText(ft.GetHighlyStructuredMessage()),
		formatLocation(ft.GetLocationMessage()),
		extractMediaCaption(ft.GetImageMessage(), ft.GetVideoMessage(), ft.GetDocumentMessage()),
	)
	buttons := make([]string, 0, len(ft.GetButtons()))
	for _, b := range ft.GetButtons() {
		switch {
		case b.GetQuickReplyButton() != nil:
			qr := b.GetQuickReplyButton()
			buttons = append(buttons, firstNonEmpty(extractHSMText(qr.GetDisplayText()), qr.GetID()))
		case b.GetUrlButton() != nil:
			u := b.GetUrlButton()
			buttons = append(buttons, formatLabelDetail(extractHSMText(u.GetDisplayText()), extractHSMText(u.GetURL())))
		case b.GetCallButton() != nil:
			c := b.GetCallButton()
			buttons = append(buttons, formatLabelDetail(extractHSMText(c.GetDisplayText()), extractHSMText(c.GetPhoneNumber())))
		}
	}
	return joinNonEmpty("\n", title, extractHSMText(ft.GetContent()), extractHSMText(ft.GetFooter()), formatButtonsLine(buttons))
}

func extractNativeFlowButtonText(name, paramsJSON string) string {
	var params struct {
		DisplayText string `json:"display_text"`
		FlowCTA     string `json:"flow_cta"`
		Title       string `json:"title"`
		URL         string `json:"url"`
		MerchantURL string `json:"merchant_url"`
		PhoneNumber string `json:"phone_number"`
		CopyCode    string `json:"copy_code"`
		Sections    []struct {
			Title string `json:"title"`
			Rows  []struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"rows"`
		} `json:"sections"`
	}

	if strings.TrimSpace(paramsJSON) != "" {
		_ = json.Unmarshal([]byte(paramsJSON), &params)
	}

	label := firstNonEmpty(params.DisplayText, params.FlowCTA, params.Title)
	detail := firstNonEmpty(params.CopyCode, params.URL, params.MerchantURL, params.PhoneNumber)
	head := formatLabelDetail(label, detail)

	var sectionLines []string
	for _, sec := range params.Sections {
		var rowItems []string
		for _, row := range sec.Rows {
			if item := joinNonEmpty(": ", row.Title, row.Description); item != "" {
				rowItems = append(rowItems, item)
			}
		}
		if len(rowItems) > 0 {
			if secTitle := strings.TrimSpace(sec.Title); secTitle != "" {
				sectionLines = append(sectionLines, fmt.Sprintf("%s [%s]", secTitle, strings.Join(rowItems, "; ")))
			} else {
				sectionLines = append(sectionLines, strings.Join(rowItems, "; "))
			}
		}
	}

	if result := joinNonEmpty(" - ", head, strings.Join(sectionLines, "; ")); result != "" {
		return result
	}
	return strings.TrimSpace(name)
}

func extractInteractiveText(im *waProto.InteractiveMessage, depth int) string {
	if im == nil || depth > 2 {
		return ""
	}
	var headerText string
	if h := im.GetHeader(); h != nil {
		headerExtra := firstNonEmpty(
			formatLocation(h.GetLocationMessage()),
			extractProductText(h.GetProductMessage()),
			extractMediaCaption(h.GetImageMessage(), h.GetVideoMessage(), h.GetDocumentMessage()),
		)
		headerText = joinNonEmpty("\n", h.GetTitle(), h.GetSubtitle(), headerExtra)
	}

	var buttons []string
	if nf := im.GetNativeFlowMessage(); nf != nil {
		for _, b := range nf.GetButtons() {
			if label := extractNativeFlowButtonText(b.GetName(), b.GetButtonParamsJSON()); label != "" {
				buttons = append(buttons, label)
			}
		}
	}

	var cardTexts []string
	if carousel := im.GetCarouselMessage(); carousel != nil {
		for _, card := range carousel.GetCards() {
			if ct := extractInteractiveText(card, depth+1); ct != "" {
				cardTexts = append(cardTexts, ct)
			}
		}
	}

	return joinNonEmpty(
		"\n",
		headerText,
		im.GetBody().GetText(),
		im.GetFooter().GetText(),
		formatButtonsLine(buttons),
		strings.Join(cardTexts, "\n---\n"),
	)
}

func extractButtonsText(bm *waProto.ButtonsMessage) string {
	if bm == nil {
		return ""
	}
	header := firstNonEmpty(
		bm.GetText(),
		formatLocation(bm.GetLocationMessage()),
		extractMediaCaption(bm.GetImageMessage(), bm.GetVideoMessage(), bm.GetDocumentMessage()),
	)
	buttons := make([]string, 0, len(bm.GetButtons()))
	for _, b := range bm.GetButtons() {
		label := b.GetButtonText().GetDisplayText()
		if label == "" && b.GetNativeFlowInfo() != nil {
			nf := b.GetNativeFlowInfo()
			label = extractNativeFlowButtonText(nf.GetName(), nf.GetParamsJSON())
		}
		if label == "" {
			label = b.GetButtonID()
		}
		buttons = append(buttons, label)
	}
	return joinNonEmpty("\n", header, bm.GetContentText(), bm.GetFooterText(), formatButtonsLine(buttons))
}

func extractListText(lm *waProto.ListMessage) string {
	if lm == nil {
		return ""
	}
	var sectionBlocks []string
	for _, sec := range lm.GetSections() {
		var lines []string
		if title := strings.TrimSpace(sec.GetTitle()); title != "" {
			lines = append(lines, title+":")
		}
		for _, row := range sec.GetRows() {
			if item := joinNonEmpty(" - ", row.GetTitle(), row.GetDescription()); item != "" {
				lines = append(lines, "- "+item)
			}
		}
		if len(lines) > 0 {
			sectionBlocks = append(sectionBlocks, strings.Join(lines, "\n"))
		}
	}
	var buttonLine string
	if btn := strings.TrimSpace(lm.GetButtonText()); btn != "" {
		buttonLine = formatButtonsLine([]string{btn})
	}
	return joinNonEmpty("\n", lm.GetTitle(), lm.GetDescription(), strings.Join(sectionBlocks, "\n"), lm.GetFooterText(), buttonLine)
}

func extractHSMText(hsm *waProto.HighlyStructuredMessage) string {
	if hsm == nil {
		return ""
	}
	if hydrated := hsm.GetHydratedHsm(); hydrated != nil {
		if text := extractTemplateText(hydrated); text != "" {
			return text
		}
	}
	params := make([]string, 0, len(hsm.GetLocalizableParams())+len(hsm.GetParams()))
	for _, lp := range hsm.GetLocalizableParams() {
		if d := strings.TrimSpace(lp.GetDefault()); d != "" {
			params = append(params, d)
			continue
		}
		if cur := lp.GetCurrency(); cur != nil && cur.GetCurrencyCode() != "" {
			params = append(params, fmt.Sprintf("%s %.2f", cur.GetCurrencyCode(), float64(cur.GetAmount1000())/1000.0))
		}
	}
	if len(params) == 0 {
		for _, p := range hsm.GetParams() {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				params = append(params, trimmed)
			}
		}
	}
	elem := strings.TrimSpace(hsm.GetElementName())
	switch {
	case elem != "" && len(params) > 0:
		return fmt.Sprintf("[Template: %s] %s", elem, strings.Join(params, ", "))
	case elem != "":
		return fmt.Sprintf("[Template: %s]", elem)
	default:
		return strings.Join(params, ", ")
	}
}

func extractMediaFromParts(img *waProto.ImageMessage, vid *waProto.VideoMessage, aud *waProto.AudioMessage, doc *waProto.DocumentMessage, timestamp string) (string, string, string, []byte, []byte, []byte, uint64) {
	if img != nil {
		return "image", "image_" + timestamp + ".jpg",
			preferredMediaPath(img.GetDirectPath(), img.GetURL()), img.GetMediaKey(), img.GetFileSHA256(), img.GetFileEncSHA256(), img.GetFileLength()
	}
	if vid != nil {
		return "video", "video_" + timestamp + ".mp4",
			preferredMediaPath(vid.GetDirectPath(), vid.GetURL()), vid.GetMediaKey(), vid.GetFileSHA256(), vid.GetFileEncSHA256(), vid.GetFileLength()
	}
	if aud != nil {
		return "audio", "audio_" + timestamp + ".ogg",
			preferredMediaPath(aud.GetDirectPath(), aud.GetURL()), aud.GetMediaKey(), aud.GetFileSHA256(), aud.GetFileEncSHA256(), aud.GetFileLength()
	}
	if doc != nil {
		filename := doc.GetFileName()
		if filename == "" {
			filename = "document_" + timestamp
		}
		return "document", filename,
			preferredMediaPath(doc.GetDirectPath(), doc.GetURL()), doc.GetMediaKey(), doc.GetFileSHA256(), doc.GetFileEncSHA256(), doc.GetFileLength()
	}
	return "", "", "", nil, nil, nil, 0
}

func extractTemplateMedia(tpl *waProto.TemplateMessage, timestamp string) (string, string, string, []byte, []byte, []byte, uint64) {
	if tpl == nil {
		return "", "", "", nil, nil, nil, 0
	}
	if im := tpl.GetInteractiveMessageTemplate(); im != nil {
		if mt, fn, u, mk, s, es, fl := extractInteractiveMedia(im, timestamp, 0); mt != "" {
			return mt, fn, u, mk, s, es, fl
		}
	}
	if ht := tpl.GetHydratedTemplate(); ht != nil {
		if mt, fn, u, mk, s, es, fl := extractMediaFromParts(ht.GetImageMessage(), ht.GetVideoMessage(), nil, ht.GetDocumentMessage(), timestamp); mt != "" {
			return mt, fn, u, mk, s, es, fl
		}
	}
	if ht := tpl.GetHydratedFourRowTemplate(); ht != nil {
		if mt, fn, u, mk, s, es, fl := extractMediaFromParts(ht.GetImageMessage(), ht.GetVideoMessage(), nil, ht.GetDocumentMessage(), timestamp); mt != "" {
			return mt, fn, u, mk, s, es, fl
		}
	}
	if ft := tpl.GetFourRowTemplate(); ft != nil {
		return extractMediaFromParts(ft.GetImageMessage(), ft.GetVideoMessage(), nil, ft.GetDocumentMessage(), timestamp)
	}
	return "", "", "", nil, nil, nil, 0
}

func extractInteractiveMedia(im *waProto.InteractiveMessage, timestamp string, depth int) (string, string, string, []byte, []byte, []byte, uint64) {
	if im == nil || depth > 2 {
		return "", "", "", nil, nil, nil, 0
	}
	if h := im.GetHeader(); h != nil {
		img := h.GetImageMessage()
		if img == nil && h.GetProductMessage() != nil {
			img = h.GetProductMessage().GetProduct().GetProductImage()
		}
		if mt, fn, u, mk, s, es, fl := extractMediaFromParts(img, h.GetVideoMessage(), nil, h.GetDocumentMessage(), timestamp); mt != "" {
			return mt, fn, u, mk, s, es, fl
		}
	}
	if f := im.GetFooter(); f != nil && f.GetAudioMessage() != nil {
		if mt, fn, u, mk, s, es, fl := extractMediaFromParts(nil, nil, f.GetAudioMessage(), nil, timestamp); mt != "" {
			return mt, fn, u, mk, s, es, fl
		}
	}
	if carousel := im.GetCarouselMessage(); carousel != nil {
		for _, card := range carousel.GetCards() {
			if mt, fn, u, mk, s, es, fl := extractInteractiveMedia(card, timestamp, depth+1); mt != "" {
				return mt, fn, u, mk, s, es, fl
			}
		}
	}
	return "", "", "", nil, nil, nil, 0
}

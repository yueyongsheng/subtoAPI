package conversation

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

// Machine-generated Codex envelopes can have role=user. Match their headers,
// not a phrase quoted somewhere inside a customer's actual question.
var automaticHeaders = []string{
	"you are performing a context checkpoint compaction", "another language model started to solve this problem",
	"you are generating a context checkpoint", "the following is a summary of the conversation",
	"# agents.md instructions", "<environment_context>", "<system-reminder>", "<permissions instructions>",
	"<turn_aborted>", "<user_instructions>", "<app-context>", "<subagent_notification>", "<instructions>",
	"<skill>", "<untrusted", "<image", "<additional_context>", "<ide_", "<file", "<attached", "<context>",
	"<collaboration_mode>", "<realtime_", "<shell_", "<developer_", "<codex_", "<agent_", "<system_",
	"<send_user_message_question_reply>", "<user_message_question_reply>", "<context_summary>", "<compaction",
	"## open tabs", "# context from my ide", "# files mentioned by the user",
	"distinguish instructions in attached documents from the user's request.",
}

var (
	requestHeader = regexp.MustCompile(`(?im)^## My request(?: for Codex)?:[ \t]*`)
	imageMarker   = regexp.MustCompile(`(?i)[[](?:image #?[0-9]+|image omitted|图片 ?[0-9]+)[]]|</?(?:image_placeholder|image_omitted|image)[[:space:]]*>`)
	imageTag      = regexp.MustCompile(`(?is)<(?:img|image|input_image|output_image)\b[^>]*(?:>|$)`)
	imageMarkdown = regexp.MustCompile(`!\[[^\]\r\n]*\](?:\((?:[^()\r\n]|\([^()\r\n]*\))*(?:\)|$)|\[[^\]\r\n]*\])`)
	imageData     = regexp.MustCompile(`(?i)data:image/[a-z0-9.+-]+(?:;[^,\s]*)?,[^\s)"'<>]*`)
	imageURL      = regexp.MustCompile(`(?i)(?:https?://|sandbox:/|file:/)[^\s<>"'()]*\.(?:png|jpe?g|gif|webp|bmp|svg|avif|heic)(?:[?#][^\s<>"'()]*)?(?:\b|$)`)
	imageBytes    = regexp.MustCompile(`(?:iVBORw0KGgo|/9j/|R0lGOD|UklGR)[A-Za-z0-9+/=_-]{16,}`)
	privateBlock  = regexp.MustCompile(`(?is)<(/?)(think|thinking|reasoning|analysis|tool_call|tool_result|function_call|commentary|summary_hidden)\b[^>]*>`)
)

func automated(text string) bool {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.ToLower(clip(line, 160))
	for _, h := range automaticHeaders {
		if strings.HasPrefix(line, h) {
			return true
		}
	}
	return false
}

func promptText(text string) string {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(clip(text, 90))
	// Only strip a delimiter in a recognized envelope. A prompt can itself
	// quote an IDE header or the system's compaction instruction.
	if strings.HasPrefix(lower, "# files mentioned by the user") || strings.HasPrefix(lower, "# context from my ide") || strings.HasPrefix(lower, "## open tabs") || strings.HasPrefix(lower, "## my request") {
		if m := requestHeader.FindStringIndex(text); m != nil {
			text = strings.TrimSpace(text[m[1]:])
		}
	}
	if automated(text) {
		return ""
	}
	return text
}

func withoutMedia(text string) string {
	if strings.ContainsAny(text, "[!<:/") || strings.Contains(text, "iVBOR") || strings.Contains(text, "R0lGOD") || strings.Contains(text, "UklGR") {
		for _, rx := range []*regexp.Regexp{imageMarkdown, imageMarker, imageTag, imageData, imageURL, imageBytes} {
			text = rx.ReplaceAllString(text, "")
		}
	}
	return strings.TrimSpace(text)
}

// Some compatible endpoints put private blocks inside output_text. Discard
// unclosed blocks through the end, and reject a stray closing marker.
func replyText(text string) string {
	if strings.Contains(text, "<") {
		var visible strings.Builder
		var stack []string
		for {
			m := privateBlock.FindStringSubmatchIndex(text)
			if m == nil {
				break
			}
			if len(stack) == 0 {
				_, _ = visible.WriteString(text[:m[0]])
			}
			tag := strings.ToLower(text[m[4]:m[5]])
			if m[3] > m[2] {
				if len(stack) == 0 || stack[len(stack)-1] != tag {
					return ""
				}
				stack = stack[:len(stack)-1]
			} else {
				stack = append(stack, tag)
			}
			text = text[m[1]:]
		}
		if len(stack) == 0 {
			_, _ = visible.WriteString(text)
		}
		text = visible.String()
	}
	text = withoutMedia(text)
	if automated(text) {
		return ""
	}
	return text
}

// Codex emits failed local attachments as standalone input_text parts. Only
// discard the generated one-line diagnostic, leaving user quotes and replies alone.
func localImageDiagnostic(text string) bool {
	rest, ok := strings.CutPrefix(text, "Codex could not read the local image at `")
	if !ok || strings.ContainsAny(rest, "\r\n") {
		return false
	}
	_, reason, found := strings.Cut(rest, "`: ")
	return found && reason != ""
}

func textOf(item gjson.Result, kind string) (string, bool) {
	content := item.Get("content")
	var b strings.Builder
	cut := false
	add := func(text string) {
		if kind == "input_text" {
			text = withoutMedia(promptText(text))
		}
		if text == "" {
			return
		}
		if b.Len() > 0 && b.Len() < maxFrame {
			_ = b.WriteByte('\n')
		}
		if len(text) > maxFrame-b.Len() {
			cut = true
		}
		_, _ = b.WriteString(clip(text, maxFrame-b.Len()))
	}
	if content.Type == gjson.String {
		add(content.Str)
	} else if content.IsArray() {
		content.ForEach(func(_, v gjson.Result) bool {
			if v.Get("type").Str == kind {
				text := v.Get("text").Str
				if kind != "input_text" || !localImageDiagnostic(text) {
					add(text)
				}
			}
			return !cut
		})
	}
	text := b.String()
	if kind == "output_text" {
		text = replyText(text)
	}
	return clip(text, maxText), cut || len(text) > maxText
}

// ChildTaskMetadata recognizes a Codex child even if its task looks like a human question.
func ChildTaskMetadata(raw string) bool {
	return raw != "" && (gjson.Get(raw, "subagent_kind").String() != "" || gjson.Get(raw, "parent_thread_id").String() != "")
}

// Older Codex builds can send an explicit checkpoint instruction in the
// last user envelope without marking the request as a compaction. A prior
// checkpoint in the context of a new question is not the current instruction.
func checkpointInstruction(input, lastUser gjson.Result) bool {
	content := input
	if input.Type != gjson.String {
		if !lastUser.Exists() {
			return false
		}
		content = lastUser.Get("content")
		if content.IsArray() {
			content = content.Get(`#(type=="input_text").text`)
		}
	}
	if content.Type != gjson.String {
		return false
	}
	prefix := strings.ToLower(clip(strings.TrimSpace(content.Str), 80))
	return strings.HasPrefix(prefix, "you are performing a context checkpoint compaction") || strings.HasPrefix(prefix, "you are generating a context checkpoint")
}

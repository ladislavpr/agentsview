package lifecycle

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// What of a transcript goes to the model.
const (
	// ExcerptBudget is how many characters of conversation go to the
	// model, newest messages first.
	ExcerptBudget = 12_000
	// summaryTailLines are the transcript lines read per session; the
	// conversation's end decides where it stands.
	summaryTailLines = 300
	// tailBytesPerLine bounds the bytes read per tail line.
	tailBytesPerLine = 10_240
	messageLimit     = 2_500
	// minMessageRoom: below this much room an older message would only
	// add a meaningless sliver.
	minMessageRoom = 200
	clipMarker     = " […] "
)

// clip shortens text to at most limit characters, keeping the start (what
// was done) and the end (what is next, or the question).
func clip(text string, limit int) string {
	t := []rune(strings.TrimSpace(text))
	if len(t) <= limit {
		return string(t)
	}
	room := limit - utf8.RuneCountInString(clipMarker)
	if room <= 0 {
		return ""
	}
	head := room * 6 / 10
	return string(t[:head]) + clipMarker + string(t[len(t)-(room-head):])
}

// convMessage is one turn of a conversation: user text, or assistant text
// and the tools it called.
type convMessage struct {
	user  bool
	text  string
	tools []string
}

// buildExcerpt renders the end of a conversation (oldest first) as plain
// text for the model, newest last, within ExcerptBudget characters. Tool
// calls are reduced to their names: the model needs the narrative, not the
// tool output.
func buildExcerpt(messages []convMessage) string {
	var parts []string
	used := 0
	for _, m := range slices.Backward(messages) {
		var names []string
		for _, name := range m.tools {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		if m.text == "" && len(names) == 0 {
			continue
		}
		label := "CLAUDE"
		if m.user {
			label = "USER"
		}
		if len(names) > 0 {
			label += " [tools: " + clip(strings.Join(names, ", "), 100) + "]"
		}
		label += ":"
		separator := 0
		if len(parts) > 0 {
			separator = 2 // "\n\n" between parts
		}
		room := ExcerptBudget - used - separator - utf8.RuneCountInString(label) - 1
		if room < minMessageRoom {
			break
		}
		part := label
		if m.text != "" {
			part += " " + clip(m.text, min(messageLimit, room))
		}
		parts = append(parts, part)
		used += separator + utf8.RuneCountInString(part)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n")
}

// transcriptLine is one JSONL transcript line, reduced to what the excerpt
// needs.
type transcriptLine struct {
	Type    string `json:"type"`
	Message *struct {
		Content jsontext.Value `json:"content"`
	} `json:"message"`
}

type contentBlock struct {
	Type string         `json:"type"`
	Text jsontext.Value `json:"text"`
	Name string         `json:"name"`
}

// lenient decodes transcript JSON the way JSON.parse accepts it.
var lenient = json.JoinOptions(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))

// readConversation reads the conversation at the end of a transcript:
// its last summaryTailLines lines, of at most tailBytesPerLine bytes each
// on average.
func readConversation(path string) ([]convMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrNoTranscript
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, ErrNoTranscript
	}
	n := min(int64(summaryTailLines*tailBytesPerLine), info.Size())
	offset := info.Size() - n
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrNoTranscript
	}
	var raws [][]byte
	for raw := range bytes.SplitSeq(buf[:read], []byte("\n")) {
		if len(raw) > 0 {
			raws = append(raws, raw)
		}
	}
	if offset > 0 && len(raws) > 0 {
		raws = raws[1:] // cut off by the read
	}
	if len(raws) > summaryTailLines {
		raws = raws[len(raws)-summaryTailLines:]
	}
	var messages []convMessage
	for _, raw := range raws {
		var l transcriptLine
		if json.Unmarshal(raw, &l, lenient) != nil {
			continue
		}
		if m, ok := lineMessage(l); ok {
			messages = append(messages, m)
		}
	}
	return messages, nil
}

var startsWithTag = regexp.MustCompile(`^<[a-zA-Z]`)

// lineMessage turns a transcript line into a conversation turn. Lines of
// other types, tool results and text Claude Code injects into user turns
// (<system-reminder>, <command-name>) are no turn.
func lineMessage(l transcriptLine) (convMessage, bool) {
	if l.Message == nil {
		return convMessage{}, false
	}
	content := l.Message.Content
	switch l.Type {
	case "user":
		var text string
		switch content.Kind() {
		case '"':
			if json.Unmarshal(content, &text, lenient) != nil {
				return convMessage{}, false
			}
		case '[':
			texts := blockTexts(content)
			if len(texts) == 0 {
				return convMessage{}, false
			}
			text = strings.Join(texts, "\n")
		default:
			return convMessage{}, false
		}
		if startsWithTag.MatchString(strings.TrimSpace(text)) {
			return convMessage{}, false
		}
		return convMessage{user: true, text: text}, true
	case "assistant":
		if content.Kind() != '[' {
			return convMessage{}, false
		}
		var blocks []contentBlock
		if json.Unmarshal(content, &blocks, lenient) != nil {
			return convMessage{}, false
		}
		m := convMessage{}
		var texts []string
		for _, b := range blocks {
			var text string
			if b.Type == "text" && b.Text.Kind() == '"' && json.Unmarshal(b.Text, &text, lenient) == nil && text != "" {
				texts = append(texts, text)
			}
			if b.Type == "tool_use" && b.Name != "" {
				m.tools = append(m.tools, b.Name)
			}
		}
		m.text = strings.Join(texts, "\n")
		return m, true
	default:
		return convMessage{}, false
	}
}

// blockTexts returns the text of each text block of a content array.
func blockTexts(content jsontext.Value) []string {
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks, lenient) != nil {
		return nil
	}
	var texts []string
	for _, b := range blocks {
		var text string
		if b.Type == "text" && b.Text.Kind() == '"' && json.Unmarshal(b.Text, &text, lenient) == nil {
			texts = append(texts, text)
		}
	}
	return texts
}

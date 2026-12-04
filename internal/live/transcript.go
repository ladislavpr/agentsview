package live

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

	"go.kenn.io/agentsview/internal/stringutil"
)

const (
	headLines            = 30
	tailLines            = 50
	headBytesPerLine     = 2048
	tailBytesPerLine     = 10240
	previewTextMaxRunes  = 200
	titleMaxRunes        = 120
	genericPromptMaxSize = 100
)

// line is one JSONL transcript line, reduced to the fields this package
// reads.
type line struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	GitBranch string `json:"gitBranch"`
	Timestamp string `json:"timestamp"`
	// AITitle is set on ai-title lines: the title Claude Code generates (also
	// its terminal tab title).
	AITitle jsontext.Value `json:"aiTitle"`
	// CustomTitle is set on custom-title lines: the /rename title, shown
	// instead of the AI title.
	CustomTitle jsontext.Value `json:"customTitle"`
	Message     *message       `json:"message"`
}

type message struct {
	StopReason string         `json:"stop_reason"`
	Content    jsontext.Value `json:"content"`
}

type block struct {
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	Name  string         `json:"name"`
	Input jsontext.Value `json:"input"`
}

// lenient decodes transcript JSON the way JSON.parse accepts it: duplicate
// names and invalid UTF-8 do not reject a line.
var lenient = json.JoinOptions(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))

// blocks returns the message content as blocks, or nil when it is not an
// array (or the line has no message).
func (l *line) blocks() ([]block, bool) {
	if l.Message == nil || l.Message.Content.Kind() != '[' {
		return nil, false
	}
	var bs []block
	if err := json.Unmarshal(l.Message.Content, &bs, lenient); err != nil {
		return nil, false
	}
	return bs, true
}

// skipped reports line types that never count as conversation.
func (l *line) skipped() bool {
	return l.Type == "progress" || l.Type == "file-history-snapshot" || l.Type == "system"
}

// parseLines splits text into lines and parses each, skipping empty and
// malformed ones.
func parseLines(text []byte) []line {
	var out []line
	for raw := range bytes.SplitSeq(text, []byte("\n")) {
		if len(raw) == 0 {
			continue
		}
		var l line
		if err := json.Unmarshal(raw, &l, lenient); err != nil {
			continue
		}
		out = append(out, l)
	}
	return out
}

func nonEmptyLines(text []byte) [][]byte {
	var out [][]byte
	for raw := range bytes.SplitSeq(text, []byte("\n")) {
		if len(raw) > 0 {
			out = append(out, raw)
		}
	}
	return out
}

// readHead parses the first lines of a transcript. A line cut off by the
// read limit fails to parse and is skipped.
func readHead(f *os.File, size int64) ([]line, error) {
	n := min(int64(headLines*headBytesPerLine), size)
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	raws := nonEmptyLines(buf[:read])
	if len(raws) > headLines {
		raws = raws[:headLines]
	}
	return parseLines(bytes.Join(raws, []byte("\n"))), nil
}

// readTail parses the last lines of a transcript. When the read starts
// inside the file its first, partial line is dropped.
func readTail(f *os.File, size int64) ([]line, error) {
	n := min(int64(tailLines*tailBytesPerLine), size)
	offset := size - n
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	raws := nonEmptyLines(buf[:read])
	if offset > 0 && len(raws) > 0 {
		raws = raws[1:]
	}
	if len(raws) > tailLines {
		raws = raws[len(raws)-tailLines:]
	}
	return parseLines(bytes.Join(raws, []byte("\n"))), nil
}

// transcriptFacts is what a scan derives from one transcript.
type transcriptFacts struct {
	sessionID   string
	startedAt   string
	branch      string
	preview     Preview
	hasError    bool
	asking      bool
	pending     bool
	aiTitle     string
	customTitle string
	promptTitle string
}

// deriveFacts computes the facts from a transcript's head and tail.
func deriveFacts(head, tail []line) transcriptFacts {
	branch := extractBranch(tail)
	if branch == "" {
		branch = extractBranch(head)
	}
	sessionID := extractSessionID(tail)
	if sessionID == "" {
		sessionID = extractSessionID(head)
	}
	return transcriptFacts{
		sessionID:   sessionID,
		startedAt:   extractStartedAt(head),
		branch:      branch,
		preview:     extractPreview(tail),
		hasError:    lastMessageHasError(tail),
		asking:      isAskingForInput(tail),
		pending:     hasPendingToolUse(tail),
		aiTitle:     newestTitle(tail, "ai-title", func(l *line) jsontext.Value { return l.AITitle }),
		customTitle: newestTitle(tail, "custom-title", func(l *line) jsontext.Value { return l.CustomTitle }),
		promptTitle: extractPromptTitle(head),
	}
}

func extractSessionID(lines []line) string {
	for _, l := range lines {
		if l.SessionID != "" {
			return l.SessionID
		}
	}
	return ""
}

func extractStartedAt(lines []line) string {
	for _, l := range lines {
		if l.Timestamp != "" {
			return l.Timestamp
		}
	}
	return ""
}

// extractBranch returns the newest gitBranch in the lines.
func extractBranch(lines []line) string {
	for _, line := range slices.Backward(lines) {
		if line.GitBranch != "" {
			return line.GitBranch
		}
	}
	return ""
}

// newestTitle returns the newest non-blank string title on lines of the
// given type. Claude Code rewrites its AI title as the conversation moves
// on, and writes the /rename title again now and then.
func newestTitle(lines []line, kind string, field func(*line) jsontext.Value) string {
	for _, l := range slices.Backward(lines) {
		if l.Type != kind {
			continue
		}
		raw := field(&l)
		if raw.Kind() != '"' {
			continue
		}
		var title string
		if err := json.Unmarshal(raw, &title, lenient); err != nil {
			continue
		}
		if title = strings.TrimSpace(title); title != "" {
			return title
		}
	}
	return ""
}

var startsWithTag = regexp.MustCompile(`^<[a-zA-Z]`)

// isSystemMessage detects text Claude Code injects into user turns, such as
// <system-reminder> or <command-name> blocks.
func isSystemMessage(text string) bool {
	return startsWithTag.MatchString(strings.TrimSpace(text))
}

var anyTag = regexp.MustCompile(`<[^>]+>`)

// stripXMLTags removes tag pairs with their content, then any remaining tag,
// and returns the trimmed rest, or "" when nothing is left.
func stripXMLTags(text string) string {
	return strings.TrimSpace(anyTag.ReplaceAllString(removeTagPairs(text), ""))
}

// removeTagPairs removes <name ...>...</name> spans, each up to the first
// matching close tag, scanning left to right like a global non-greedy
// regular expression with a back-reference (which RE2 lacks).
func removeTagPairs(text string) string {
	var b strings.Builder
	i := 0
	for i < len(text) {
		if text[i] == '<' {
			if end, ok := matchTagPair(text, i); ok {
				i = end
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// matchTagPair matches <name( attrs)?>...</name> at start and returns the
// index after the close tag.
func matchTagPair(text string, start int) (int, bool) {
	j := start + 1
	if j >= len(text) || !isASCIILetter(text[j]) {
		return 0, false
	}
	j++
	for j < len(text) && (isASCIILetter(text[j]) || isASCIIDigit(text[j]) || text[j] == '-') {
		j++
	}
	name := text[start+1 : j]
	if j < len(text) && isSpace(text[j]) {
		k := strings.IndexByte(text[j:], '>')
		if k < 0 {
			return 0, false
		}
		j += k
	}
	if j >= len(text) || text[j] != '>' {
		return 0, false
	}
	j++
	closeTag := "</" + name + ">"
	k := strings.Index(text[j:], closeTag)
	if k < 0 {
		return 0, false
	}
	return j + k + len(closeTag), true
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isASCIIDigit(c byte) bool  { return c >= '0' && c <= '9' }
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// userMessageText extracts the text of a user turn. Current Claude Code
// writes a content-block array, older transcripts a plain string. A turn
// without text blocks (a tool result) has no text.
func userMessageText(l *line) (string, bool) {
	if l.Message == nil {
		return "", false
	}
	switch l.Message.Content.Kind() {
	case '"':
		var s string
		if err := json.Unmarshal(l.Message.Content, &s, lenient); err != nil {
			return "", false
		}
		return s, true
	case '[':
		var raws []jsontext.Value
		if err := json.Unmarshal(l.Message.Content, &raws, lenient); err != nil {
			return "", false
		}
		var texts []string
		for _, raw := range raws {
			var b struct {
				Type string         `json:"type"`
				Text jsontext.Value `json:"text"`
			}
			if json.Unmarshal(raw, &b, lenient) != nil || b.Type != "text" || b.Text.Kind() != '"' {
				continue
			}
			var s string
			if json.Unmarshal(b.Text, &s, lenient) == nil {
				texts = append(texts, s)
			}
		}
		if len(texts) == 0 {
			return "", false
		}
		return strings.Join(texts, "\n"), true
	default:
		return "", false
	}
}

func truncate(s string, maxRunes int) string {
	return stringutil.TruncateRunes(s, maxRunes, "")
}

var commandWarnings = []struct {
	pattern *regexp.Regexp
	warning string
}{
	{regexp.MustCompile(`\$\(`), "Command contains $() command substitution"},
	{regexp.MustCompile("`[^`]+`"), "Command contains backtick substitution"},
	{regexp.MustCompile(`\|\s*(sudo|bash|sh|zsh)\b`), "Pipes to shell interpreter"},
	{regexp.MustCompile(`\brm\s+(-\w*r|-\w*f)`), "Recursive or forced file deletion"},
	{regexp.MustCompile(`\bsudo\b`), "Runs with elevated privileges"},
	{regexp.MustCompile(`--force|--hard`), "Uses force/hard flag"},
	{regexp.MustCompile(`\beval\b`), "Uses eval"},
}

func detectCommandWarnings(name string, input jsontext.Value) []string {
	warnings := []string{}
	if name != "Bash" {
		return warnings
	}
	cmd, ok := inputString(input, "command")
	if !ok {
		return warnings
	}
	for _, w := range commandWarnings {
		if w.pattern.MatchString(cmd) {
			warnings = append(warnings, w.warning)
		}
	}
	return warnings
}

// inputString returns a string member of a tool input object.
func inputString(input jsontext.Value, key string) (string, bool) {
	if input.Kind() != '{' {
		return "", false
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(input, &fields, lenient); err != nil {
		return "", false
	}
	raw, ok := fields[key]
	if !ok || raw.Kind() != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s, lenient); err != nil {
		return "", false
	}
	return s, true
}

// firstShortString returns the first string member of a tool input object,
// in document order, that is not empty and at most previewTextMaxRunes long.
func firstShortString(input jsontext.Value) string {
	if input.Kind() != '{' {
		return ""
	}
	dec := jsontext.NewDecoder(bytes.NewReader(input), lenient)
	if _, err := dec.ReadToken(); err != nil {
		return ""
	}
	for dec.PeekKind() == '"' {
		if _, err := dec.ReadToken(); err != nil {
			return ""
		}
		value, err := dec.ReadValue()
		if err != nil {
			return ""
		}
		if value.Kind() != '"' {
			continue
		}
		var s string
		if json.Unmarshal(value, &s, lenient) != nil {
			continue
		}
		if n := utf8.RuneCountInString(s); n > 0 && n <= previewTextMaxRunes {
			return s
		}
	}
	return ""
}

func summarizeToolInput(name string, input jsontext.Value) string {
	switch name {
	case "Bash":
		s, _ := inputString(input, "command")
		return truncate(s, previewTextMaxRunes)
	case "Edit", "Read", "Write":
		s, _ := inputString(input, "file_path")
		return s
	case "Glob":
		s, _ := inputString(input, "pattern")
		return s
	case "Grep":
		if s, ok := inputString(input, "pattern"); ok {
			return "/" + s + "/"
		}
		return ""
	case "Skill":
		s, _ := inputString(input, "skill")
		return s
	case "AskUserQuestion":
		return firstQuestion(input)
	case "Agent":
		if s, ok := inputString(input, "description"); ok {
			return s
		}
		s, _ := inputString(input, "prompt")
		return truncate(s, previewTextMaxRunes)
	default:
		return firstShortString(input)
	}
}

// firstQuestion is the text of the first question an AskUserQuestion call
// asks, so a card can show what the session wants to know.
func firstQuestion(input jsontext.Value) string {
	var call struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &call, lenient) != nil || len(call.Questions) == 0 {
		return ""
	}
	return truncate(call.Questions[0].Question, previewTextMaxRunes)
}

func isClear(text string) bool {
	return text == "/clear" || strings.Contains(text, "<command-name>/clear</command-name>")
}

// extractPreview summarizes the end of a conversation: the last user
// message, the last assistant text, and the tool calls of the last
// assistant turn. /clear starts over.
func extractPreview(lines []line) Preview {
	p := Preview{LastTools: []ToolUse{}}
	for i := range lines {
		l := &lines[i]
		if l.skipped() || l.Message == nil {
			continue
		}
		switch l.Type {
		case "user":
			raw, ok := userMessageText(l)
			if !ok {
				continue
			}
			text := strings.TrimSpace(raw)
			if isClear(text) {
				p = Preview{LastTools: []ToolUse{}}
				continue
			}
			if isSystemMessage(text) {
				if cleaned := stripXMLTags(text); cleaned != "" {
					p.LastUserMessage = truncate(cleaned, previewTextMaxRunes)
					p.AssistantIsNewer = false
					p.MessageCount++
				}
				continue
			}
			p.LastUserMessage = truncate(text, previewTextMaxRunes)
			p.AssistantIsNewer = false
			p.MessageCount++
		case "assistant":
			blocks, ok := l.blocks()
			if !ok {
				continue
			}
			p.MessageCount++
			tools := []ToolUse{}
			for _, b := range blocks {
				if b.Type == "text" && b.Text != "" {
					p.LastAssistantText = truncate(b.Text, previewTextMaxRunes)
				}
				if b.Type == "tool_use" && b.Name != "" {
					description, _ := inputString(b.Input, "description")
					tools = append(tools, ToolUse{
						Name:        b.Name,
						Input:       summarizeToolInput(b.Name, b.Input),
						Description: description,
						Warnings:    detectCommandWarnings(b.Name, b.Input),
					})
				}
			}
			p.LastTools = tools
			p.AssistantIsNewer = true
		}
	}
	return p
}

// lastMeaningful returns the newest line that is a conversation message.
func lastMeaningful(lines []line) *line {
	for _, l := range slices.Backward(lines) {
		if l.skipped() || l.Message == nil {
			continue
		}
		return &l
	}
	return nil
}

// lastMessageHasError reports whether the last message is an assistant turn
// whose text mentions both "error" and "failed".
func lastMessageHasError(lines []line) bool {
	l := lastMeaningful(lines)
	if l == nil || l.Type != "assistant" {
		return false
	}
	blocks, _ := l.blocks()
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			lower := strings.ToLower(b.Text)
			if strings.Contains(lower, "error") && strings.Contains(lower, "failed") {
				return true
			}
		}
	}
	return false
}

// hasPendingToolUse reports whether the last message is an assistant turn
// that requested a tool whose result has not come back: the CLI may be
// waiting for the user to approve it.
func hasPendingToolUse(lines []line) bool {
	l := lastMeaningful(lines)
	if l == nil || l.Type != "assistant" {
		return false
	}
	blocks, _ := l.blocks()
	for _, b := range blocks {
		if b.Type == "tool_use" {
			return true
		}
	}
	return false
}

var greetingPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(hey|hi|hello)[\s!.,]*what can i help`),
	regexp.MustCompile(`(?i)^(hey|hi|hello)[\s!.,]*how can i (help|assist)`),
	regexp.MustCompile(`(?i)what (can|would you like me to|shall) i help.*with`),
	regexp.MustCompile(`(?i)how can i (help|assist) you`),
}

// isAskingForInput reports whether the last assistant turn asks the user for
// a decision or permission mid-task. Greetings and offers to help do not
// count.
func isAskingForInput(lines []line) bool {
	var last *line
	var lastBlocks []block
	assistantTurns := 0
	toolUseInSession := false
	for _, current := range slices.Backward(lines) {
		l := &current
		if l.skipped() {
			continue
		}
		if l.Type == "assistant" {
			if blocks, ok := l.blocks(); ok {
				assistantTurns++
				if last == nil {
					last, lastBlocks = l, blocks
				}
				for _, b := range blocks {
					if b.Type == "tool_use" {
						toolUseInSession = true
					}
				}
			}
		}
		// A user line before any assistant turn: Claude is not the last
		// speaker.
		if l.Type == "user" && last == nil {
			return false
		}
	}
	if last == nil {
		return false
	}
	var texts []string
	for _, b := range lastBlocks {
		if b.Type == "tool_use" {
			return false
		}
		if b.Type == "text" && b.Text != "" {
			texts = append(texts, b.Text)
		}
	}
	if last.Message.StopReason != "end_turn" {
		return false
	}
	// The first answer of a session without tool use is a greeting or a
	// direct answer, not a mid-task question.
	if assistantTurns <= 1 && !toolUseInSession {
		return false
	}
	if len(texts) == 0 {
		return false
	}
	full := strings.Join(texts, "\n")
	for _, g := range greetingPatterns {
		if g.MatchString(strings.TrimSpace(full)) {
			return false
		}
	}
	lower := strings.ToLower(full)
	has := func(s string) bool { return strings.Contains(lower, s) }
	switch {
	case has("shall i proceed"), has("should i proceed"),
		has("shall i go ahead"), has("should i go ahead"),
		has("would you like me to"),
		has("please confirm"),
		has("which approach"), has("which option"),
		has("do you want me to"),
		has("before i ") && strings.Contains(full, "?"),
		has("is that okay"), has("does that look right"),
		has("let me know") && (has("prefer") || has("choose") || has("decision")):
		return true
	}
	return false
}

var (
	genericPrompt = regexp.MustCompile(`(?i)^(implement|start|work on|fix|do)\s+(the\s+)?(linear|referenced|ticket)`)
	headingPrefix = regexp.MustCompile(`^#+\s*`)
)

// extractPromptTitle returns the first line of the first real user prompt,
// without a Markdown heading marker and cut to titleMaxRunes. Injected
// system text is stripped, and short generic prompts such as "implement the
// ticket" are skipped.
func extractPromptTitle(head []line) string {
	for i := range head {
		l := &head[i]
		if l.Type != "user" || l.Message == nil {
			continue
		}
		raw, ok := userMessageText(l)
		if !ok {
			continue
		}
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		if isSystemMessage(text) {
			if text = stripXMLTags(text); text == "" {
				continue
			}
		}
		if genericPrompt.MatchString(text) && utf8.RuneCountInString(text) < genericPromptMaxSize {
			continue
		}
		first := ""
		for candidate := range strings.SplitSeq(text, "\n") {
			if strings.TrimSpace(candidate) != "" {
				first = candidate
				break
			}
		}
		title := headingPrefix.ReplaceAllString(first, "")
		if utf8.RuneCountInString(title) > titleMaxRunes {
			title = truncate(title, titleMaxRunes-3) + "..."
		}
		return title
	}
	return ""
}

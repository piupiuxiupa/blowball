package agent

import (
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	goldmarkutil "github.com/yuin/goldmark/util"
)

const anchorMCPPrefix = "anchor_mcp:mcp__"

type citationDraftIndex struct {
	Source string
	Links  []citationLink
}

type citationFormatError struct {
	LinkID string `json:"link_id"`
	Error  string `json:"error"`
}

type citationLinkFormat struct {
	Canonical string
	Label     string
	Err       string
}

type citationFormatOutcome struct {
	Normalized string
	Links      map[string]citationLinkFormat
	Errors     []citationFormatError
}

// indexCitationDraft assigns stable source spans without deciding whether any
// link is valid. Fenced and inline code and images are not citation links.
func indexCitationDraft(source string) citationDraftIndex {
	index := citationDraftIndex{Source: source, Links: make([]citationLink, 0)}
	for i := 0; i < len(source); {
		if end, ok := skipFencedCode(source, i); ok {
			i = end
			continue
		}
		if source[i] == '`' {
			if end, ok := skipInlineCode(source, i); ok {
				i = end
				continue
			}
		}
		if source[i] == '\\' && i+1 < len(source) && markdownEscapable(source[i+1]) {
			i += 2
			continue
		}
		if source[i] != '[' {
			i++
			continue
		}
		link, end, ok := scanCitationLink(source, i)
		if !ok {
			i++
			continue
		}
		image := i > 0 && source[i-1] == '!' && (i < 2 || source[i-2] != '\\')
		if !image {
			link.ID = fmt.Sprintf("link-%d", len(index.Links)+1)
			index.Links = append(index.Links, link)
		}
		i = end
	}
	return index
}

// skipFencedCode recognizes up to three leading spaces before a backtick or
// tilde fence. It returns the first byte after the closing fence line.
func skipFencedCode(source string, start int) (int, bool) {
	if start > 0 && source[start-1] != '\n' {
		return 0, false
	}
	i := start
	for i < len(source) && i-start < 3 && source[i] == ' ' {
		i++
	}
	if i >= len(source) || source[i] != '`' && source[i] != '~' {
		return 0, false
	}
	marker := source[i]
	run := markerRun(source, i, marker)
	if run < 3 {
		return 0, false
	}
	openingEnd := lineEnd(source, i+run)
	if openingEnd >= len(source) {
		return len(source), true
	}
	for pos := openingEnd + 1; pos < len(source); {
		next := lineEnd(source, pos)
		line := source[pos:next]
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if indent <= 3 && markerRun(trimmed, 0, marker) >= run && strings.TrimSpace(trimmed[markerRun(trimmed, 0, marker):]) == "" {
			if next < len(source) {
				return next + 1, true
			}
			return next, true
		}
		if next >= len(source) {
			return len(source), true
		}
		pos = next + 1
	}
	return len(source), true
}

func skipInlineCode(source string, start int) (int, bool) {
	run := markerRun(source, start, '`')
	for i := start + run; i < len(source); i++ {
		if source[i] != '`' {
			continue
		}
		candidate := markerRun(source, i, '`')
		if candidate == run {
			return i + run, true
		}
		i += candidate - 1
	}
	return 0, false
}

func markerRun(source string, start int, marker byte) int {
	if start < 0 || start >= len(source) || source[start] != marker {
		return 0
	}
	end := start
	for end < len(source) && source[end] == marker {
		end++
	}
	return end - start
}

func lineEnd(source string, start int) int {
	if offset := strings.IndexByte(source[start:], '\n'); offset >= 0 {
		return start + offset
	}
	return len(source)
}

// scanCitationLink parses one label/target span. Malformed citation-like spans
// are retained so the post-review format phase can reject and safely unwrap them.
func scanCitationLink(source string, start int) (citationLink, int, bool) {
	closeLabel, targetStart, ok := citationLabelEnd(source, start)
	if !ok {
		end := lineEnd(source, start)
		raw := source[start:end]
		if !citationLike(raw) {
			return citationLink{}, start + 1, false
		}
		return citationLink{Start: start, End: end, Raw: raw, Citation: true, malformed: true, label: source[start+1 : end]}, end, true
	}
	end := targetStart
	for end < len(source) && source[end] != '\n' {
		if source[end] == '\\' && end+1 < len(source) {
			end += 2
			continue
		}
		if source[end] == ')' {
			break
		}
		end++
	}
	label := source[closeLabel[0]:closeLabel[1]]
	if end >= len(source) || source[end] != ')' {
		raw := source[start:end]
		if !citationLike(raw) {
			return citationLink{}, end, false
		}
		return citationLink{Start: start, End: end, Raw: raw, Citation: true, malformed: true, label: label}, end, true
	}
	target := source[targetStart:end]
	return citationLink{
		Start: start, End: end + 1, Raw: source[start : end+1],
		Citation: citationTarget(target), label: label, target: target,
	}, end + 1, true
}

// citationLabelEnd returns the decoded-label byte bounds and target start.
func citationLabelEnd(source string, start int) ([2]int, int, bool) {
	depth := 1
	for i := start + 1; i < len(source); i++ {
		switch source[i] {
		case '\\':
			if i+1 < len(source) {
				i++
			}
		case '`':
			if end, ok := skipInlineCode(source, i); ok {
				i = end - 1
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 && i+1 < len(source) && source[i+1] == '(' {
				return [2]int{start + 1, i}, i + 2, true
			}
			if depth == 0 {
				return [2]int{}, 0, false
			}
		case '\n':
			return [2]int{}, 0, false
		}
	}
	return [2]int{}, 0, false
}

func citationLike(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "anchor_mcp:") || strings.Contains(lower, "](http://") || strings.Contains(lower, "](https://")
}

func citationTarget(target string) bool {
	lower := strings.ToLower(target)
	return strings.HasPrefix(lower, "anchor_mcp:") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// validateCitationDraft performs only syntax, encoding, and URL-safety checks.
// It deliberately performs no source-ledger or value-containment lookup.
func validateCitationDraft(index citationDraftIndex) citationFormatOutcome {
	outcome := citationFormatOutcome{
		Links:  make(map[string]citationLinkFormat, len(index.Links)),
		Errors: make([]citationFormatError, 0),
	}
	replacements := make(map[int]string, len(index.Links))
	for _, link := range index.Links {
		result := citationLinkFormat{Canonical: link.Raw, Label: link.label}
		if link.malformed {
			result.Err = "citation must be one complete [label](target) link"
		} else {
			label, err := decodeCitationLabel(link.label)
			if err != nil {
				result.Err = err.Error()
			} else {
				result.Label = label
				result.Canonical, result.Err = canonicalCitationLink(link, label)
			}
		}
		outcome.Links[link.ID] = result
		if result.Err != "" {
			outcome.Errors = append(outcome.Errors, citationFormatError{LinkID: link.ID, Error: result.Err})
			continue
		}
		replacements[link.Start] = result.Canonical
	}
	outcome.Normalized = renderCitationSpans(index, replacements)
	return outcome
}

func decodeCitationLabel(raw string) (string, error) {
	label := strings.TrimSpace(raw)
	if label == "" {
		return "", errors.New("citation label must not be empty")
	}
	if strings.ContainsAny(label, "\r\n") {
		return "", errors.New("citation label must be a single line")
	}
	if nested := indexCitationDraft(label); len(nested.Links) != 0 {
		return "", errors.New("citation label must not contain a nested link")
	}
	var decoded strings.Builder
	for i := 0; i < len(label); i++ {
		if label[i] != '\\' {
			decoded.WriteByte(label[i])
			continue
		}
		if i+1 >= len(label) || !markdownEscapable(label[i+1]) {
			return "", errors.New("citation label contains an invalid backslash escape")
		}
		i++
		decoded.WriteByte(label[i])
	}
	return decoded.String(), nil
}

var markdownCharacterReferencePattern = regexp.MustCompile(`&(?:#[0-9]{1,7}|#[xX][0-9A-Fa-f]{1,6}|[A-Za-z][A-Za-z0-9]*);`)

// decodeMarkdownCharacterReferences follows CommonMark: named and numeric
// character references require a semicolon and are decoded exactly once.
// Unknown entity names remain literal instead of decoding a valid prefix.
func decodeMarkdownCharacterReferences(raw string) string {
	return markdownCharacterReferencePattern.ReplaceAllStringFunc(raw, func(reference string) string {
		if reference[1] == '#' {
			return html.UnescapeString(reference)
		}
		entity, ok := goldmarkutil.LookUpHTML5EntityByName(reference[1 : len(reference)-1])
		if !ok {
			return reference
		}
		return string(entity.Characters)
	})
}

func canonicalCitationLink(link citationLink, label string) (string, string) {
	target := decodeMarkdownCharacterReferences(link.target)
	if target == "" {
		return "", "citation link target must not be empty"
	}
	if dangerousLinkScheme(target) {
		return "", "citation link scheme is not allowed"
	}
	if strings.ContainsAny(target, " \t\r\n\\()[]<>") {
		return "", "citation link target must percent-encode whitespace, brackets, backslashes, and parentheses"
	}
	if strings.HasPrefix(strings.ToLower(target), "anchor_mcp:") {
		canonical, err := canonicalMCPAnchor(target)
		if err != nil {
			return "", err.Error()
		}
		return "[" + escapeMarkdownLinkLabel(label) + "](" + canonical + ")", ""
	}
	if strings.HasPrefix(strings.ToLower(target), "http://") || strings.HasPrefix(strings.ToLower(target), "https://") {
		if err := validateInternetCitationURL(target); err != nil {
			return "", err.Error()
		}
		return "[" + escapeMarkdownLinkLabel(label) + "](" + escapeMarkdownLinkTarget(target) + ")", ""
	}
	return "[" + escapeMarkdownLinkLabel(label) + "](" + escapeMarkdownLinkTarget(target) + ")", ""
}

func canonicalMCPAnchor(target string) (string, error) {
	payload, ok := strings.CutPrefix(target, anchorMCPPrefix)
	if !ok {
		return "", errors.New("anchor_mcp target must be anchor_mcp:mcp__<server>__<tool>")
	}
	if strings.Count(payload, "__") != 1 || strings.Contains(payload, "___") {
		return "", errors.New("ambiguous anchor_mcp target: percent-encode every underscore in server and tool as %5F so __ is only the separator")
	}
	serverRaw, toolRaw, _ := strings.Cut(payload, "__")
	server, err := url.PathUnescape(serverRaw)
	if err != nil {
		return "", errors.New("anchor_mcp server has invalid percent encoding")
	}
	toolName, err := url.PathUnescape(toolRaw)
	if err != nil {
		return "", errors.New("anchor_mcp tool has invalid percent encoding")
	}
	if server == "" || toolName == "" {
		return "", errors.New("anchor_mcp server and tool must not be empty")
	}
	return anchorMCPPrefix + escapeMCPAnchorComponent(server) + "__" + escapeMCPAnchorComponent(toolName), nil
}

func dangerousLinkScheme(target string) bool {
	scheme, _, found := strings.Cut(target, ":")
	if !found {
		return false
	}
	switch strings.ToLower(scheme) {
	case "javascript", "vbscript", "data", "file":
		return true
	default:
		return false
	}
}

func validateInternetCitationURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid url")
	}
	if !parsed.IsAbs() || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("url must be an absolute http(s) URL")
	}
	if parsed.User != nil {
		return errors.New("url must not contain userinfo")
	}
	return nil
}

// degradeCitationDraft preserves only links approved by the reviewer and valid
// in code. Other citations become readable labels; malformed spans become
// non-clickable text while ordinary safe links and all answer data remain.
func degradeCitationDraft(index citationDraftIndex, format citationFormatOutcome, approved map[string]bool, reviewAvailable bool) string {
	replacements := make(map[int]string, len(index.Links))
	for _, link := range index.Links {
		result := format.Links[link.ID]
		switch {
		case !link.Citation && result.Err == "":
			replacements[link.Start] = result.Canonical
		case reviewAvailable && approved[link.ID] && result.Err == "":
			replacements[link.Start] = result.Canonical
		case link.malformed:
			replacements[link.Start] = escapeMarkdownLinkLabel(link.Raw)
		case result.Label != "":
			replacements[link.Start] = escapeMarkdownLinkLabel(result.Label)
		default:
			replacements[link.Start] = escapeMarkdownLinkLabel(link.Raw)
		}
	}
	return renderCitationSpans(index, replacements)
}

func renderCitationSpans(index citationDraftIndex, replacements map[int]string) string {
	var output strings.Builder
	output.Grow(len(index.Source))
	last := 0
	for _, link := range index.Links {
		replacement, ok := replacements[link.Start]
		if !ok {
			continue
		}
		output.WriteString(index.Source[last:link.Start])
		output.WriteString(replacement)
		last = link.End
	}
	output.WriteString(index.Source[last:])
	return output.String()
}

func escapeMCPAnchorComponent(value string) string {
	return strings.ReplaceAll(url.PathEscape(value), "_", "%5F")
}

func escapeMarkdownLinkLabel(value string) string {
	return strings.NewReplacer(
		`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
		"<", `\<`, ">", `\>`, "|", `\|`, "&", `\&`, "~", `\~`, "!", `\!`,
	).Replace(value)
}

func escapeMarkdownLinkTarget(value string) string {
	return strings.NewReplacer(
		"&", "&amp;", "\\", "%5C", " ", "%20", "(", "%28", ")", "%29", "\t", "%09", "\r", "%0D", "\n", "%0A",
	).Replace(value)
}

func markdownEscapable(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

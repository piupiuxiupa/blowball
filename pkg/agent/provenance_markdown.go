package agent

import (
	"errors"
	"net/url"
	"strings"
)

const anchorMCPPrefix = "anchor_mcp:mcp__"

// escapeMCPAnchorComponent makes the double-underscore separator unambiguous.
// PathEscape deliberately leaves '_' alone, so encode it after path escaping;
// the frontend's decodeURIComponent and our PathUnescape both restore it.
func escapeMCPAnchorComponent(value string) string {
	return strings.ReplaceAll(url.PathEscape(value), "_", "%5F")
}

// parseCitationMarkdown parses exactly one inline Markdown link. The decoded
// label is the evidence value; the target supplies only a candidate identity,
// which the current-Run ledger must still prove.
func parseCitationMarkdown(raw string) (citationRequest, error) {
	if raw == "" {
		return citationRequest{}, errors.New("markdown must not be empty")
	}
	if strings.ContainsAny(raw, "\r\n") {
		return citationRequest{}, errors.New("markdown must contain exactly one single-line link")
	}
	label, target, err := splitCitationMarkdownLink(raw)
	if err != nil {
		return citationRequest{}, err
	}
	content := strings.TrimSpace(label)
	if err := validateCitationValue(content); err != nil {
		return citationRequest{}, err
	}

	if payload, ok := strings.CutPrefix(target, anchorMCPPrefix); ok {
		if strings.Count(payload, "__") != 1 || strings.Contains(payload, "___") {
			return citationRequest{}, errors.New("ambiguous anchor_mcp target: percent-encode every underscore in server and tool as %5F so __ is only the separator")
		}
		serverRaw, toolRaw, found := strings.Cut(payload, "__")
		if !found {
			return citationRequest{}, errors.New("anchor_mcp target must be anchor_mcp:mcp__<server>__<tool>")
		}
		server, err := url.PathUnescape(serverRaw)
		if err != nil {
			return citationRequest{}, errors.New("anchor_mcp server has invalid percent encoding")
		}
		toolName, err := url.PathUnescape(toolRaw)
		if err != nil {
			return citationRequest{}, errors.New("anchor_mcp tool has invalid percent encoding")
		}
		if server == "" || toolName == "" {
			return citationRequest{}, errors.New("anchor_mcp server and tool must not be empty")
		}
		return citationRequest{
			content: content, kind: provenanceTypeMCP, mcpServer: server, mcpTool: toolName,
		}, nil
	}

	if err := validateInternetCitationURL(target); err != nil {
		return citationRequest{}, err
	}
	return citationRequest{content: content, kind: provenanceTypeInternet, url: target}, nil
}

// splitCitationMarkdownLink separates one [label](target) without accepting
// prose around it. Labels support CommonMark's ASCII-punctuation backslash
// escapes; targets use percent encoding instead of Markdown backslash escapes.
func splitCitationMarkdownLink(raw string) (string, string, error) {
	if !strings.HasPrefix(raw, "[") {
		return "", "", errors.New("markdown must be exactly one [label](target) link")
	}
	var label strings.Builder
	targetStart := -1
	for i := 1; i < len(raw); {
		switch raw[i] {
		case '\\':
			if i+1 >= len(raw) || !markdownEscapable(raw[i+1]) {
				return "", "", errors.New("markdown label contains an invalid backslash escape")
			}
			label.WriteByte(raw[i+1])
			i += 2
		case '[':
			return "", "", errors.New("markdown label must not contain an unescaped nested link or bracket")
		case ']':
			if i+1 >= len(raw) || raw[i+1] != '(' {
				return "", "", errors.New("markdown link label must close with ](")
			}
			targetStart = i + 2
		default:
			label.WriteByte(raw[i])
			i++
		}
		if targetStart >= 0 {
			break
		}
	}
	if targetStart < 0 || !strings.HasSuffix(raw, ")") {
		return "", "", errors.New("markdown must be exactly one complete [label](target) link")
	}
	target := raw[targetStart : len(raw)-1]
	if target == "" {
		return "", "", errors.New("markdown link target must not be empty")
	}
	// The canonical renderer percent-encodes target separators. Rejecting their
	// raw forms prevents extra links, trailing prose, and ambiguous parentheses.
	if strings.ContainsAny(target, " \t\\()[]<>") {
		return "", "", errors.New("markdown link target must percent-encode whitespace, brackets, backslashes, and parentheses")
	}
	return label.String(), target, nil
}

// markdownEscapable matches CommonMark's ASCII punctuation ranges.
func markdownEscapable(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

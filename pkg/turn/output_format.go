package turn

import "fmt"

// OutputFormat is a turn-local artifact preference. The zero value means auto.
type OutputFormat string

// ParseOutputFormat accepts only the canonical API values; auto has no preference.
func ParseOutputFormat(value string) (OutputFormat, error) {
	switch value {
	case "", "auto":
		return "", nil
	case "html", "docx", "pptx", "pdf", "xlsx", "md":
		return OutputFormat(value), nil
	default:
		return "", fmt.Errorf("output_format must be auto, html, docx, pptx, pdf, xlsx, or md (got %q)", value)
	}
}

// Extension returns the preferred artifact's extension, or empty for auto.
func (f OutputFormat) Extension() string {
	switch f {
	case "html", "docx", "pptx", "pdf", "xlsx", "md":
		return "." + string(f)
	default:
		return ""
	}
}

package turn

import "fmt"

// OutputFormat is a turn-local artifact preference. The zero value means auto.
type OutputFormat string

// ParseOutputFormat accepts only the canonical API values; auto has no preference.
func ParseOutputFormat(value string) (OutputFormat, error) {
	switch value {
	case "", "auto":
		return "", nil
	case "html", "docx", "pdf", "xlsx", "md":
		return OutputFormat(value), nil
	default:
		return "", fmt.Errorf("output_format must be auto, html, docx, pdf, xlsx, or md (got %q)", value)
	}
}

// preferenceBlock renders only concrete, controlled values for the live user message.
func (f OutputFormat) preferenceBlock() string {
	extension := f.Extension()
	if extension == "" {
		return ""
	}
	return fmt.Sprintf(`<artifact_output_preference>
scope: current_turn
format: %s
extension: %s
apply_only_when_an_artifact_is_otherwise_needed: true
</artifact_output_preference>`, f, extension)
}

// Extension returns the preferred artifact's extension, or empty for auto.
func (f OutputFormat) Extension() string {
	switch f {
	case "html", "docx", "pdf", "xlsx", "md":
		return "." + string(f)
	default:
		return ""
	}
}

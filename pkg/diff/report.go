package diff

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Counts tallies changes by severity.
func Counts(changes []Change) (breaking, warning, info int) {
	for _, ch := range changes {
		switch ch.Severity {
		case Breaking:
			breaking++
		case Warning:
			warning++
		default:
			info++
		}
	}
	return
}

func (ch Change) subject() string {
	var parts []string
	if ch.Operation != "" {
		parts = append(parts, ch.Operation)
	}
	if ch.Location != "" {
		parts = append(parts, ch.Location)
	}
	return strings.Join(parts, " › ")
}

// WriteText writes a terminal report.
func WriteText(w io.Writer, changes []Change) error {
	if len(changes) == 0 {
		_, err := fmt.Fprintln(w, "No API changes.")
		return err
	}
	b, wn, i := Counts(changes)
	fmt.Fprintf(w, "%d breaking, %d warning, %d info\n", b, wn, i)
	icon := map[Severity]string{Breaking: "❌", Warning: "⚠️ ", Info: "  "}
	for _, ch := range changes {
		if _, err := fmt.Fprintf(w, "%s %-8s %s: %s\n", icon[ch.Severity], ch.Severity, ch.subject(), ch.Message); err != nil {
			return err
		}
	}
	return nil
}

// WriteMarkdown writes a report suited to a pull-request comment: breaking
// changes and warnings listed, additive changes folded away.
func WriteMarkdown(w io.Writer, changes []Change) error {
	var sb strings.Builder
	sb.WriteString("## API changes\n\n")
	if len(changes) == 0 {
		sb.WriteString("No changes to the API.\n")
		_, err := io.WriteString(w, sb.String())
		return err
	}
	b, wn, i := Counts(changes)
	fmt.Fprintf(&sb, "**%d breaking** · %d warning · %d non-breaking\n\n", b, wn, i)
	section := func(sev Severity, title string, fold bool) {
		var items []Change
		for _, ch := range changes {
			if ch.Severity == sev {
				items = append(items, ch)
			}
		}
		if len(items) == 0 {
			return
		}
		if fold {
			fmt.Fprintf(&sb, "<details><summary>%s (%d)</summary>\n\n", title, len(items))
		} else {
			fmt.Fprintf(&sb, "### %s\n\n", title)
		}
		for _, ch := range items {
			fmt.Fprintf(&sb, "- %s%s\n", mdSubject(ch), mdEscape(ch.Message))
		}
		if fold {
			sb.WriteString("\n</details>\n")
		}
		sb.WriteString("\n")
	}
	section(Breaking, "❌ Breaking", false)
	section(Warning, "⚠️ Warnings", false)
	section(Info, "Non-breaking changes", true)
	_, err := io.WriteString(w, sb.String())
	return err
}

func mdSubject(ch Change) string {
	var parts []string
	if ch.Operation != "" {
		parts = append(parts, "`"+strings.ReplaceAll(ch.Operation, "`", "'")+"`")
	}
	if ch.Location != "" {
		parts = append(parts, mdEscape(ch.Location))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " › ") + ": "
}

// mdEscape keeps names from a spec (which may come from any repository) from
// injecting markup into a PR comment.
func mdEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "<", "&lt;", ">", "&gt;", "[", `\[`, "]", `\]`, "|", `\|`, "\n", " ")
	return r.Replace(s)
}

// WriteJSON writes the changes as a JSON array.
func WriteJSON(w io.Writer, changes []Change) error {
	if changes == nil {
		changes = []Change{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(changes)
}

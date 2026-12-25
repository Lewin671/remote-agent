package lists

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
)

type inputField struct {
	name, text string
	isText     bool
}

// ApprovalInput lays a tool's JSON input out to be read: the file it is about alone on the first
// line, an edit as the lines it takes out and puts in, any other field by its name, and line breaks
// as line breaks. Every field shows, and what is not a JSON object shows as it came.
func ApprovalInput(input string) string {
	if fields := inputFields(input); fields != nil {
		return layInput(fields)
	}
	// A long input arrives cut off, nearly always inside its last text.
	for _, note := range []string{ApprovalTruncatedNote, "…"} {
		head, cut := strings.CutSuffix(input, note)
		if !cut {
			continue
		}
		// The cut may leave part of an escape: at most five characters of \u1234.
		for n := len(head); n > 0 && n >= len(head)-5; n-- {
			if fields := inputFields(head[:n] + `"}`); fields != nil {
				return layInput(fields) + note
			}
		}
	}
	return input
}

// inputFields reads one JSON object in its own order; nil if it is anything else.
func inputFields(input string) []inputField {
	dec := json.NewDecoder(strings.NewReader(input))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []inputField
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok || name == "" || strings.ContainsAny(name, ":\n") {
			return nil
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil
		}
		f := inputField{name: name, text: string(raw)}
		if raw[0] == '"' {
			f.isText = json.Unmarshal(raw, &f.text) == nil
		}
		out = append(out, f)
	}
	if _, err := dec.Token(); err != nil {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return out
}

func layInput(fields []inputField) string {
	if file := onlyFields(fields, "file_path", "content"); file["file_path"] != "" && file["content"] != "" {
		return file["file_path"] + "\n\n" + strings.TrimSuffix(file["content"], "\n")
	}
	if edit := onlyFields(fields, "file_path", "old_string", "new_string", "replace_all"); edit["file_path"] != "" && edit["old_string"]+edit["new_string"] != "" {
		out := edit["file_path"]
		if all := edit["replace_all"]; all != "" && all != "false" {
			out += "\nreplace_all: " + all
		}
		was, is := edit["old_string"], edit["new_string"]
		whole := (was == "" || strings.HasSuffix(was, "\n")) && (is == "" || strings.HasSuffix(is, "\n"))
		return out + "\n" + marked("- ", was, whole) + marked("+ ", is, whole)
	}
	var lines []string
	for i, f := range fields {
		switch {
		case i == 0 && f.name == "file_path" && f.text != "":
			lines = append(lines, f.text)
		case f.isText && f.text == "":
			lines = append(lines, f.name+`: ""`)
		case f.isText && strings.Contains(f.text, "\n"):
			lines = append(lines, f.name+":"+marked("  ", f.text, true))
		default:
			lines = append(lines, f.name+": "+f.text)
		}
	}
	return strings.Join(lines, "\n")
}

// onlyFields maps the fields to their text; nil if one is not of names or comes twice.
func onlyFields(fields []inputField, names ...string) map[string]string {
	out := make(map[string]string, len(fields))
	for _, f := range fields {
		if _, twice := out[f.name]; twice || !slices.Contains(names, f.name) {
			return nil
		}
		out[f.name] = f.text
	}
	return out
}

// marked puts each line of text on a line of its own behind mark; nothing for no text.
// Of whole lines, the last break ends a line and starts none.
func marked(mark, text string, whole bool) string {
	if text == "" {
		return ""
	}
	if whole {
		text = strings.TrimSuffix(text, "\n")
	}
	return "\n" + mark + strings.ReplaceAll(text, "\n", "\n"+mark)
}

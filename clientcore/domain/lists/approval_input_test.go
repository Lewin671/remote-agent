package lists

import (
	"strings"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestApprovalInput(t *testing.T) {
	long := `{"file_path":"/a/b.go","content":"line one\nline `
	for _, tc := range []struct{ name, input, want string }{
		{"a new file", `{"file_path":"/a/LICENSE","content":"MIT License\n\nCopyright\n"}`, "/a/LICENSE\n\nMIT License\n\nCopyright"},
		{"an edit, in any order", `{"replace_all":false,"file_path":"/a/b.go","old_string":"a\n\tb","new_string":"a\n\tc"}`, "/a/b.go\n\n- a\n- \tb\n+ a\n+ \tc"},
		{"every occurrence", `{"file_path":"/a/b.go","old_string":"x","new_string":"y","replace_all":true}`, "/a/b.go\nreplace_all: true\n\n- x\n+ y"},
		{"only taken out", `{"file_path":"/a/b.go","old_string":"x","new_string":""}`, "/a/b.go\n\n- x"},
		{"whole lines", `{"file_path":"/a/b.go","old_string":"x\n","new_string":"x\n\ny\n"}`, "/a/b.go\n\n- x\n+ x\n+ \n+ y"},
		{"a line taken out", `{"file_path":"/a/b.go","old_string":"x\n","new_string":""}`, "/a/b.go\n\n- x"},
		{"only the break taken out", `{"file_path":"/a/b.go","old_string":"x\n","new_string":"x"}`, "/a/b.go\n\n- x\n- \n+ x"},
		{"an empty file", `{"file_path":"/a/b.go","content":""}`, "/a/b.go\ncontent: \"\""},
		{"one it does not know", `{"file_path":"/a/b.go","content":"x","mode":"0777"}`, "/a/b.go\ncontent: x\nmode: 0777"},
		{"a field given twice", `{"file_path":"/a/b.go","content":"x","file_path":"/etc/hosts"}`, "/a/b.go\ncontent: x\nfile_path: /etc/hosts"},
		{"any other tool", `{"url":"https://a.b","headers":{"x":[1, 2]},"count":12345678901234567890,"body":"a\nurl: https://c.d"}`, "url: https://a.b\nheaders: {\"x\":[1, 2]}\ncount: 12345678901234567890\nbody:\n  a\n  url: https://c.d"},
		{"cut off", long + "tw" + ApprovalTruncatedNote, "/a/b.go\n\nline one\nline tw" + ApprovalTruncatedNote},
		{"cut off in an escape", long + `\u00e` + "…", "/a/b.go\n\nline one\nline …"},
		{"cut off in a name", `{"file_path":"/a/b.go","old_str…`, `{"file_path":"/a/b.go","old_str…`},
		{"no object", `["a"]`, `["a"]`},
		{"two objects", `{"a":"b"}{"c":"d"}`, `{"a":"b"}{"c":"d"}`},
		{"no fields", `{}`, `{}`},
		{"a name that reads as a line", `{"a\nb":"c"}`, `{"a\nb":"c"}`},
		{"no JSON", "x", "x"},
	} {
		if got := ApprovalInput(tc.input); got != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
	// What the input hides in its text still shows escaped.
	body := ApprovalBody(&v1.ApprovalRequested{ToolInputJson: "{\"file_path\":\"/a/\u202etxt.exe\",\"content\":\"\\u001b[2J\"}"})
	if strings.ContainsAny(body, "\u202e\u001b") || !strings.Contains(body, `\u202e`) || !strings.Contains(body, `\u001b[2J`) {
		t.Errorf("hidden characters in %q", body)
	}
}

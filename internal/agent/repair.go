// Tool-call repair. Open-weight models served through vLLM or Ollama often
// get the tool-call format slightly wrong: the call arrives as text in the
// reply instead of a structured call (when the server's parser does not
// recognise the model's format), the arguments are not quite JSON, or the
// model uses the tool and argument names of the harness it was trained in.
// Without repair each of these ends the attempt; with it the work goes on.

package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// toolAliases maps names other harnesses use to relay's tools.
var toolAliases = map[string]string{
	"read": "read_file", "view": "read_file", "cat": "read_file", "open_file": "read_file",
	"write": "write_file", "create_file": "write_file", "create": "write_file",
	"edit": "edit_file", "str_replace": "edit_file", "str_replace_editor": "edit_file", "replace": "edit_file",
	"replace_in_file": "edit_file", "apply_edit": "edit_file",
	"bash": "run_command", "shell": "run_command", "execute": "run_command", "exec": "run_command",
	"run": "run_command", "terminal": "run_command", "execute_command": "run_command",
	"ls": "list_files", "list_dir": "list_files", "list_directory": "list_files",
	"search": "grep", "search_files": "grep", "grep_search": "grep", "ripgrep": "grep",
	"glob": "find_files", "find": "find_files", "file_search": "find_files",
}

// argAliases maps argument names other harnesses use to relay's.
var argAliases = map[string]string{
	"file_path": "path", "filepath": "path", "filename": "path", "file": "path", "target_file": "path",
	"directory": "path", "dir": "path",
	"old_str": "old", "old_string": "old", "old_text": "old", "search": "old",
	"new_str": "new", "new_string": "new", "new_text": "new", "replacement": "new",
	"text": "content", "contents": "content", "file_text": "content",
	"cmd": "command", "script": "command",
	"query": "pattern", "regex": "pattern",
	"start_line": "offset", "line": "offset", "lines": "limit", "max_lines": "limit",
}

// canonicalTool resolves a tool name a model sent.
func canonicalTool(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimPrefix(n, "functions.")
	if a, ok := toolAliases[n]; ok {
		return a
	}
	return n
}

// canonicalArgs renames aliased argument keys, keeping a real key if the
// model sent both.
func canonicalArgs(tool string, in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	for k, v := range in {
		a, ok := argAliases[strings.ToLower(k)]
		if !ok || a == k {
			continue
		}
		// "search" means old text for an edit, but a pattern for grep.
		if k == "search" && tool == "grep" {
			a = "pattern"
		}
		if _, exists := in[a]; !exists {
			out[a] = v
			delete(out, k)
		}
	}
	return out
}

func knownTool(name string, tools []toolSpec) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func toolNames(tools []toolSpec) string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

// schemaHint shows the argument names a tool takes, required ones first.
func schemaHint(name string, tools []toolSpec) string {
	for _, t := range tools {
		if t.Name != name {
			continue
		}
		props, _ := t.Schema["properties"].(map[string]any)
		req, _ := t.Schema["required"].([]string)
		isReq := map[string]bool{}
		for _, r := range req {
			isReq[r] = true
		}
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if isReq[keys[i]] != isReq[keys[j]] {
				return isReq[keys[i]]
			}
			return keys[i] < keys[j]
		})
		parts := make([]string, len(keys))
		for i, k := range keys {
			typ, _ := props[k].(map[string]any)["type"].(string)
			opt := ""
			if !isReq[k] {
				opt = "?"
			}
			parts[i] = fmt.Sprintf("%q%s: %s", k, opt, typ)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return "{}"
}

var trailingComma = regexp.MustCompile(`,\s*([}\]])`)

// parseArgs decodes a tool call's arguments. Empty means none. It repairs
// the common breakages: a code fence around the JSON, text around the
// object, trailing commas, and arguments sent as a JSON string holding the
// object. The bool reports whether repair was needed.
func parseArgs(raw string) (map[string]any, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return map[string]any{}, false, nil
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(s), &in); err == nil {
		return in, false, nil
	}
	var inner string
	if json.Unmarshal([]byte(s), &inner) == nil { // double-encoded
		if m, _, err := parseArgs(inner); err == nil {
			return m, true, nil
		}
	}
	fixed := stripFence(s)
	if obj, ok := firstObject(fixed); ok {
		fixed = obj
	}
	fixed = trailingComma.ReplaceAllString(fixed, "$1")
	err := json.Unmarshal([]byte(fixed), &in)
	if err != nil {
		// Code in a string value is where small models break JSON: a raw
		// newline, or a quote left unescaped (Python's """ docstrings).
		if json.Unmarshal([]byte(escapeStrings(fixed)), &in) != nil {
			return nil, false, err
		}
	}
	return in, true, nil
}

// escapeStrings repairs string values in almost-JSON: raw newlines, tabs and
// carriage returns become escapes, and a quote inside a string is escaped
// unless what follows it (after spaces) could end the value: , } ] : or the
// end of the text. A string that itself holds `", ` is not recoverable.
func escapeStrings(s string) string {
	var b strings.Builder
	inStr, esc := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case !inStr:
			if c == '"' {
				inStr = true
			}
			b.WriteByte(c)
		case esc:
			esc = false
			b.WriteByte(c)
		case c == '\\':
			esc = true
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '"':
			if endsValue(s[i+1:]) {
				inStr = false
				b.WriteByte(c)
			} else {
				b.WriteString(`\"`)
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// endsValue reports whether rest, after spaces, starts the way text after a
// JSON string can.
func endsValue(rest string) bool {
	t := strings.TrimLeft(rest, " \t\r\n")
	return t == "" || strings.IndexByte(",}]:", t[0]) >= 0
}

// looksLikeCall reports whether a reply that yielded no calls was trying to
// make one: a <tool_call> tag, or a "name" naming one of the tools beside
// "arguments" or "parameters". The harness then says the call was broken
// instead of taking the reply as the final answer.
func looksLikeCall(text string, tools []toolSpec) bool {
	if strings.Contains(text, "<tool_call>") || strings.Contains(text, "<function=") {
		return true
	}
	if !strings.Contains(text, `"arguments"`) && !strings.Contains(text, `"parameters"`) {
		return false
	}
	for _, t := range tools {
		if strings.Contains(text, `"name": "`+t.Name+`"`) || strings.Contains(text, `"name":"`+t.Name+`"`) {
			return true
		}
	}
	return false
}

func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
}

// firstObject returns the first balanced {...} in s, respecting strings.
func firstObject(s string) (string, bool) {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", false
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case esc:
			esc = false
		case inStr && c == '\\':
			esc = true
		case c == '"':
			inStr = !inStr
		case inStr:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return s[start : i+1], true
			}
		}
	}
	return "", false
}

var (
	hermesCall = regexp.MustCompile(`(?s)<tool_call>\s*(.*?)\s*</tool_call>`)
	xmlCall    = regexp.MustCompile(`(?s)<function=([\w.-]+)>(.*?)</function>`)
	xmlParam   = regexp.MustCompile(`(?s)<parameter=([\w.-]+)>\n?(.*?)\n?</parameter>`)
	fencedJSON = regexp.MustCompile("(?s)```(?:json|tool_call|tool)?\\s*\\n(\\{.*?\\})\\s*\\n?```")
)

// callsFromText finds tool calls a model wrote in its reply text, in the
// formats open models use: Hermes/Qwen <tool_call>{json}</tool_call>,
// Qwen3-Coder's <function=name><parameter=key>value</parameter></function>,
// a fenced JSON block, or a reply that is only a JSON object. Only calls to
// real tools count, so ordinary JSON in an answer is left alone. It returns
// the calls and the text without them.
func callsFromText(text string, tools []toolSpec) ([]hCall, string) {
	var calls []hCall
	add := func(name string, args map[string]any) bool {
		name = canonicalTool(name)
		if !knownTool(name, tools) {
			return false
		}
		b, _ := json.Marshal(args)
		calls = append(calls, hCall{ID: fmt.Sprintf("repair_%d", len(calls)+1), Name: name, Args: string(b)})
		return true
	}
	rest := tagCalls(text, add)
	if len(calls) == 0 {
		rest = jsonCalls(text, add)
	}
	rest = strings.ReplaceAll(rest, "</tool_call>", "")
	return calls, strings.TrimSpace(rest)
}

// tagCalls takes calls in the tagged formats (<tool_call>, <function=>) out
// of text, handing each to add, and returns what is left.
func tagCalls(text string, add func(string, map[string]any) bool) string {
	rest := text
	for _, m := range hermesCall.FindAllStringSubmatch(text, -1) {
		if name, args, ok := jsonCall(m[1]); ok && add(name, args) {
			rest = strings.Replace(rest, m[0], "", 1)
		}
	}
	for _, m := range xmlCall.FindAllStringSubmatch(text, -1) {
		args := map[string]any{}
		for _, p := range xmlParam.FindAllStringSubmatch(m[2], -1) {
			args[p[1]] = xmlValue(p[2])
		}
		if add(m[1], args) {
			rest = strings.Replace(rest, m[0], "", 1)
		}
	}
	return rest
}

// jsonCalls takes calls written as fenced JSON blocks, or a reply that is
// only a JSON object, out of text.
func jsonCalls(text string, add func(string, map[string]any) bool) string {
	rest, found := text, false
	for _, m := range fencedJSON.FindAllStringSubmatch(text, -1) {
		if name, args, ok := jsonCall(m[1]); ok && add(name, args) {
			rest, found = strings.Replace(rest, m[0], "", 1), true
		}
	}
	if found {
		return rest
	}
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}") {
		if name, args, ok := jsonCall(t); ok && add(name, args) {
			return ""
		}
	}
	return rest
}

// jsonCall reads {"name": ..., "arguments"|"parameters"|"input"|"args": ...}.
func jsonCall(s string) (string, map[string]any, bool) {
	obj, _, err := parseArgs(s)
	if err != nil {
		return "", nil, false
	}
	name, _ := obj["name"].(string)
	if name == "" {
		if f, ok := obj["function"].(map[string]any); ok { // {"function": {"name", "arguments"}}
			name, _ = f["name"].(string)
			obj = f
		}
	}
	if name == "" {
		return "", nil, false
	}
	for _, k := range []string{"arguments", "parameters", "input", "args"} {
		switch v := obj[k].(type) {
		case map[string]any:
			return name, v, true
		case string:
			if m, _, err := parseArgs(v); err == nil {
				return name, m, true
			}
		}
	}
	return name, map[string]any{}, true
}

// xmlValue keeps a parameter as text, except obvious numbers and booleans.
func xmlValue(s string) any {
	switch t := strings.TrimSpace(s); t {
	case "true":
		return true
	case "false":
		return false
	default:
		var n float64
		if _, err := fmt.Sscanf(t, "%g", &n); err == nil && fmt.Sprint(n) == t {
			return n
		}
	}
	return s
}

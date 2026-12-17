package core

import (
	"fmt"
	"strings"
	"unicode"
)

// Section은 INI 파일의 [이름] 하나. 키는 소문자다.
type Section struct {
	Name string
	Keys map[string]string
}

// Opt는 값과 키가 있는지를 돌려준다.
func (s Section) Opt(k string) (string, bool) { v, ok := s.Keys[k]; return v, ok }

// ParseINI는 Python configparser와 같은 문법을 읽는다: "="와 ":" 구분자, "#" / ";" 주석 줄,
// 줄 끝 주석, 들여쓴 이어지는 줄, [DEFAULT] 값 상속. 중복은 오류다.
// inline은 줄 끝 주석으로 볼 문자다 (앞에 공백이 있을 때).
func ParseINI(text, inline string) ([]Section, error) {
	var out []Section
	defaults := map[string]string{}
	var cur map[string]string
	key, keyIndent := "", 0
	seen := map[string]bool{}
	for i, raw := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line := strings.TrimRightFunc(raw, unicode.IsSpace)
		body := strings.TrimSpace(line)
		if strings.HasPrefix(body, "#") || strings.HasPrefix(body, ";") {
			continue
		}
		for j := 1; j < len(line); j++ {
			if strings.IndexByte(inline, line[j]) >= 0 && (line[j-1] == ' ' || line[j-1] == '\t') {
				body = strings.TrimSpace(line[:j])
				break
			}
		}
		if body == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
		if key != "" && indent > keyIndent {
			cur[key] = strings.TrimSpace(cur[key] + "\n" + body)
			continue
		}
		if body[0] == '[' {
			end := strings.LastIndexByte(body, ']')
			if end < 0 {
				return nil, fmt.Errorf("line %d: missing ']'", i+1)
			}
			name := body[1:end]
			key = ""
			if name == "DEFAULT" {
				cur = defaults
				continue
			}
			if seen[name] {
				return nil, fmt.Errorf("line %d: section [%s] already exists", i+1, name)
			}
			seen[name] = true
			cur = map[string]string{}
			out = append(out, Section{name, cur})
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("line %d: no section header before %q", i+1, body)
		}
		eq := strings.IndexAny(body, "=:")
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: expected key = value, got %q", i+1, body)
		}
		key, keyIndent = strings.ToLower(strings.TrimSpace(body[:eq])), indent
		if _, dup := cur[key]; dup {
			return nil, fmt.Errorf("line %d: duplicate key '%s'", i+1, key)
		}
		cur[key] = strings.TrimSpace(body[eq+1:])
	}
	for _, s := range out {
		for k, v := range defaults {
			if _, ok := s.Keys[k]; !ok {
				s.Keys[k] = v
			}
		}
	}
	return out, nil
}

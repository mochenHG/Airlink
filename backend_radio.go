package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed resources/war-thunder-radio.txt
var radioPhrases string

var (
	colorTags     = regexp.MustCompile(`(?i)</?color(?:=#[0-9a-f]{6}(?:[0-9a-f]{2})?)?>`)
	pointCall     = regexp.MustCompile(`^(?:(?:attack|defend)(?:the)?[a-z]point|(?:进攻|攻击|防守|保卫)[a-z]点|(?:атакуйте|защищайте)точку[a-zа-я])$`)
	gridSuffix    = regexp.MustCompile(`(?i)[\[（(【]\s*[a-zа-я]{1,2}\s*\d{1,2}(?:\s*[,，]\s*(?:alt\.?|altitude|высота|高度?)\s*\d{1,5}\s*(?:m|ft|м|米|英尺)?)?\s*[\]）)】]\s*[!！.。]?$`)
	airSuffix     = regexp.MustCompile(`(?:azimuth\d{1,3}thealtitudeisabout\d{1,5}|азимут\d{1,3}высотаоколо\d{1,5}|方位\d{1,3}高度约\d{1,5}(?:快抬头看)?)$`)
	fixedRadio    = make(map[string]bool)
	targetedRadio [][2]string
)

func init() {
	for line := range strings.SplitSeq(radioPhrases, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if before, after, ok := strings.Cut(line, "%s"); ok {
			targetedRadio = append(targetedRadio, [2]string{radioKey(before), radioKey(after)})
		} else {
			fixedRadio[radioKey(line)] = true
		}
	}
}

func radioKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func isRadio(text string) bool {
	raw := gridSuffix.ReplaceAllString(strings.ReplaceAll(text, "\u200b", ""), "")
	key := airSuffix.ReplaceAllString(radioKey(raw), "")
	if key == "" {
		return false
	}
	if fixedRadio[key] || pointCall.MatchString(key) {
		return true
	}
	for _, call := range targetedRadio {
		if strings.HasPrefix(key, call[0]) && strings.HasSuffix(key, call[1]) && len(key) > len(call[0])+len(call[1]) {
			if utf8.RuneCountInString(key[len(call[0]):len(key)-len(call[1])]) <= 64 {
				return true
			}
		}
	}
	return false
}

var cleanEscapes = strings.NewReplacer("\\t", " ", "\\T", " ", "\u200b", "", "\ufeff", "")

func cleanChat(text string) string {
	text = cleanEscapes.Replace(colorTags.ReplaceAllString(text, ""))
	if strings.Contains(text, "/t") || strings.Contains(text, "/T") {
		data := []rune(text)
		for i := 0; i+1 < len(data); i++ {
			if data[i] != '/' || (data[i+1] != 't' && data[i+1] != 'T') {
				continue
			}
			if (i > 0 && (unicode.IsLetter(data[i-1]) || unicode.IsNumber(data[i-1]))) ||
				(i+2 < len(data) && (unicode.IsLetter(data[i+2]) || unicode.IsNumber(data[i+2]))) {
				continue
			}
			data[i], data[i+1] = ' ', ' '
		}
		text = string(data)
	}
	return strings.Join(strings.Fields(text), " ")
}

func chatMode(s string) string {
	label := cleanChat(s)
	switch strings.ToLower(label) {
	case "team", "队伍", "隊伍", "友军", "己方队友", "команда", "チーム", "아군":
		return "Team"
	case "all", "全部", "全体", "所有人", "公屏全体", "все", "全員", "전체":
		return "All"
	case "squad", "小队", "小隊", "黑车小队", "отряд", "分隊", "편대":
		return "Squad"
	}
	return label
}

// War Thunder sometimes emits unescaped controls, trailing commas and several
// concatenated JSON values. Correct syntax only outside quoted string escapes.
func cleanChatJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(data))
	quoted, escaped := false, false
	for _, c := range data {
		if c < 32 {
			if c != '\n' && c != '\t' && c != '\r' {
				continue
			}
			if quoted {
				c = ' '
			}
		}
		if !quoted && (c == ']' || c == '}') {
			i := len(out) - 1
			for i >= 0 && out[i] <= ' ' {
				i--
			}
			if i >= 0 && out[i] == ',' {
				out = out[:i]
			}
		}
		if c == '"' && !escaped {
			quoted = !quoted
		}
		escaped = quoted && c == '\\' && !escaped
		out = append(out, c)
	}
	return out
}

type rawChat struct {
	ID                *int `json:"id"`
	Mode, Sender, Msg string
	Enemy             bool
	Time              float64
}

func parseGameChat(data []byte) ([]rawChat, error) {
	decoder := json.NewDecoder(bytes.NewReader(cleanChatJSON(data)))
	var batch []rawChat
	found := false
	for {
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if value[0] == '{' {
			var envelope struct{ Messages json.RawMessage }
			if err := json.Unmarshal(value, &envelope); err != nil {
				return nil, err
			}
			value = envelope.Messages
		}
		if len(value) == 0 || value[0] != '[' {
			continue
		}
		found = true
		var items []json.RawMessage
		if err := json.Unmarshal(value, &items); err != nil {
			return nil, err
		}
		for _, item := range items {
			// Only the integer ID is mandatory. A malformed optional field
			// must not discard a player's valid message or stall the cursor.
			var row struct {
				ID                             *int
				Mode, Sender, Msg, Enemy, Time any
			}
			if err := json.Unmarshal(item, &row); err != nil || row.ID == nil || *row.ID < 0 || *row.ID > 2147483647 {
				continue
			}
			m := rawChat{ID: row.ID}
			m.Mode, _ = row.Mode.(string)
			m.Sender, _ = row.Sender.(string)
			m.Msg, _ = row.Msg.(string)
			m.Time, _ = row.Time.(float64)
			m.Enemy, _ = row.Enemy.(bool)
			m.Mode, m.Sender, m.Msg = chatMode(m.Mode), cleanChat(m.Sender), cleanChat(m.Msg)
			batch = append(batch, m)
		}
	}
	if !found {
		return nil, errors.New("invalid /gamechat response")
	}
	return batch, nil
}

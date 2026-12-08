package vault

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"easyzip/internal/store"
)

// MaxImportBytes 是导入文件的硬上限（SPEC §9.2：≤10MB）。
const MaxImportBytes = 10 << 20

// Parsed 是导入文件里的一行/一个条目，Index 从 1 开始用于回报。
type Parsed struct {
	Entry Entry
	Index int
}

// ImportConflict 是同名但密码不同的条目。未开启覆盖时保留原条目。
type ImportConflict struct {
	Name  string `json:"name"`
	Index int    `json:"index"`
}

// InvalidItem 是字段不合法、被跳过的条目。
type InvalidItem struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// ImportResult 是导入结果。
type ImportResult struct {
	Total       int              `json:"total"`
	Imported    int              `json:"imported"`
	Overwritten int              `json:"overwritten"`
	Skipped     int              `json:"skipped"`
	Conflicts   []ImportConflict `json:"conflicts,omitempty"`
	Invalid     []InvalidItem    `json:"invalid,omitempty"`
}

// ParseError 是导入文件无法解析。
type ParseError struct {
	Message string
}

func (e *ParseError) Error() string { return e.Message }

// Export 是导出文件形状。
type Export struct {
	Version    int     `json:"version"`
	ExportedAt string  `json:"exportedAt"`
	Entries    []Entry `json:"entries"`
}

// NormalizeFormat 把扩展名或 Content-Type 归一为 json/csv/txt。
func NormalizeFormat(format string) string {
	v := strings.ToLower(strings.TrimSpace(format))
	switch {
	case v == "json" || v == "application/json" || strings.HasSuffix(v, ".json"):
		return "json"
	case v == "csv" || v == "text/csv" || strings.HasSuffix(v, ".csv"):
		return "csv"
	case v == "txt" || v == "text" || v == "text/plain" || strings.HasSuffix(v, ".txt"):
		return "txt"
	default:
		return ""
	}
}

// FormatFromName 按文件名扩展名推断导入格式。
func FormatFromName(name string) string {
	return NormalizeFormat(filepath.Ext(name))
}

// Parse 解析 JSON、CSV 或 TXT 导入内容。
func Parse(data []byte, format string) ([]Parsed, error) {
	switch NormalizeFormat(format) {
	case "json":
		return parseJSON(data)
	case "csv":
		return parseCSV(data)
	case "txt":
		return parseTXT(data)
	default:
		return nil, &ParseError{Message: "导入格式必须是 JSON、CSV 或 TXT"}
	}
}

// Import 解析并合并导入内容。同名同密码跳过；同名不同密码在 overwrite 为真
// 时覆盖，否则记入 Conflicts。
func (s *Service) Import(uid string, data []byte, format string, overwrite bool) (ImportResult, error) {
	if len(data) > MaxImportBytes {
		return ImportResult{}, &ParseError{Message: "导入文件超过 10MB"}
	}
	parsed, err := Parse(data, format)
	if err != nil {
		return ImportResult{}, err
	}

	res := ImportResult{Total: len(parsed)}
	valid := make([]Parsed, 0, len(parsed))
	for _, p := range parsed {
		p.Entry.ID = ""
		p.Entry.CreatedAt = ""
		p.Entry.LastUsedAt = ""
		p.Entry.Source = SourceImport
		if err := normalizeEntry(&p.Entry); err != nil {
			res.Invalid = append(res.Invalid, InvalidItem{Index: p.Index, Reason: err.Error()})
			continue
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		return res, nil
	}

	key, err := s.ensureKey(uid)
	if err != nil {
		return ImportResult{}, err
	}
	err = s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		entries, err := decodeEntries(key, old, found)
		if err != nil {
			return nil, err
		}
		index := make(map[string]int, len(entries))
		for i := range entries {
			index[entries[i].Name] = i
		}
		for _, p := range valid {
			if i, ok := index[p.Entry.Name]; ok {
				if entries[i].Password == p.Entry.Password {
					res.Skipped++
					continue
				}
				if !overwrite {
					res.Skipped++
					res.Conflicts = append(res.Conflicts, ImportConflict{Name: p.Entry.Name, Index: p.Index})
					continue
				}
				updated := entries[i]
				updated.Password = p.Entry.Password
				updated.Tags = cloneTags(p.Entry.Tags)
				updated.Note = p.Entry.Note
				entries[i] = updated
				res.Overwritten++
				continue
			}
			if len(entries) >= MaxEntries {
				return nil, ErrTooManyEntries
			}
			id, err := newID()
			if err != nil {
				return nil, err
			}
			e := p.Entry
			e.ID = id
			e.CreatedAt = nowUTC()
			entries = append(entries, e)
			index[e.Name] = len(entries) - 1
			res.Imported++
		}
		return encryptEntries(key, entries)
	})
	if err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

// Export 返回含明文密码、标签与备注的导出文档。
func (s *Service) Export(uid string) (Export, error) {
	entries, err := s.List(uid)
	if err != nil {
		return Export{}, err
	}
	return Export{Version: fileVersion, ExportedAt: nowUTC(), Entries: entries}, nil
}

func parseJSON(data []byte) ([]Parsed, error) {
	type wire struct {
		Name     string   `json:"name"`
		Password string   `json:"password"`
		Tags     []string `json:"tags"`
		Note     string   `json:"note"`
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}

	var list []wire
	if trimmed[0] == '{' {
		var wrapped struct {
			Entries []wire `json:"entries"`
		}
		if err := json.Unmarshal(trimmed, &wrapped); err != nil {
			return nil, &ParseError{Message: "JSON 解析失败：" + err.Error()}
		}
		list = wrapped.Entries
	} else {
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, &ParseError{Message: "JSON 解析失败：" + err.Error()}
		}
	}
	out := make([]Parsed, 0, len(list))
	for i, w := range list {
		out = append(out, Parsed{Index: i + 1, Entry: Entry{
			Name:     w.Name,
			Password: w.Password,
			Tags:     w.Tags,
			Note:     w.Note,
			Source:   SourceImport,
		}})
	}
	return out, nil
}

func parseCSV(data []byte) ([]Parsed, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	header, err := r.Read()
	if err == io.EOF {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	if err != nil {
		return nil, &ParseError{Message: "CSV 解析失败：" + err.Error()}
	}
	cols := make(map[string]int, len(header))
	for i, h := range header {
		cols[strings.ToLower(strings.TrimSpace(h))] = i
	}
	nameCol, ok := cols["name"]
	if !ok {
		return nil, &ParseError{Message: "CSV 缺少 name 列"}
	}
	passwordCol, hasPassword := cols["password"]
	tagsCol, hasTags := cols["tags"]
	noteCol, hasNote := cols["note"]

	out := make([]Parsed, 0)
	line := 1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			return nil, &ParseError{Message: fmt.Sprintf("CSV 第 %d 行解析失败：%v", line, err)}
		}
		get := func(idx int, ok bool) string {
			if !ok || idx >= len(rec) {
				return ""
			}
			return rec[idx]
		}
		out = append(out, Parsed{Index: line, Entry: Entry{
			Name:     get(nameCol, true),
			Password: get(passwordCol, hasPassword),
			Tags:     splitTags(get(tagsCol, hasTags)),
			Note:     get(noteCol, hasNote),
			Source:   SourceImport,
		}})
	}
	if len(out) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	return out, nil
}

func parseTXT(data []byte) ([]Parsed, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1<<20)

	out := make([]Parsed, 0)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		name, password := text, ""
		if i := strings.IndexByte(text, '\t'); i >= 0 {
			name, password = text[:i], text[i+1:]
		} else if i := strings.IndexByte(text, ':'); i >= 0 {
			name, password = text[:i], text[i+1:]
		}
		out = append(out, Parsed{Index: line, Entry: Entry{
			Name:     strings.TrimSpace(name),
			Password: password,
			Tags:     []string{},
			Source:   SourceImport,
		}})
	}
	if err := sc.Err(); err != nil {
		return nil, &ParseError{Message: "TXT 读取失败：" + err.Error()}
	}
	if len(out) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	return out, nil
}

func splitTags(v string) []string {
	if strings.TrimSpace(v) == "" {
		return []string{}
	}
	return strings.FieldsFunc(v, func(r rune) bool { return r == '|' || r == ';' })
}

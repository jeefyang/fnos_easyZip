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

// exportVersion 是导出文档版本；导入兼容旧版本。
const exportVersion = 2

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
	Total         int              `json:"total"`
	Imported      int              `json:"imported"`
	Overwritten   int              `json:"overwritten"`
	Skipped       int              `json:"skipped"`
	ImportedIDs   []string         `json:"importedIds,omitempty"`
	NeedsCategory bool             `json:"needsCategory,omitempty"`
	Conflicts     []ImportConflict `json:"conflicts,omitempty"`
	Invalid       []InvalidItem    `json:"invalid,omitempty"`
}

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
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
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

// Import 解析并合并导入内容。密码全局唯一：库内已存在的密码跳过；
// 同名不同密码在 overwrite 为真时覆盖，否则记入 Conflicts。未命名的
// 条目由服务端自动命名，未填分类的条目保存为 default。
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
	hadCategory := false
	for _, p := range parsed {
		p.Entry.ID = ""
		p.Entry.CreatedAt = ""
		p.Entry.UpdatedAt = ""
		p.Entry.LastUsedAt = ""
		p.Entry.UseCount = 0
		p.Entry.Source = SourceImport
		if p.Entry.Password == "" {
			res.Invalid = append(res.Invalid, InvalidItem{Index: p.Index, Reason: "密码不能为空"})
			continue
		}
		if err := normalizeEntry(&p.Entry); err != nil {
			res.Invalid = append(res.Invalid, InvalidItem{Index: p.Index, Reason: err.Error()})
			continue
		}
		if len(p.Entry.Tags) > 0 {
			hadCategory = true
		} else {
			p.Entry.Tags = []string{"default"}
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
		byName := make(map[string]int, len(entries))
		byPassword := make(map[string]int, len(entries))
		for i := range entries {
			byName[entries[i].Name] = i
			if _, exists := byPassword[entries[i].Password]; !exists {
				byPassword[entries[i].Password] = i
			}
		}
		now := nowUTC()
		changed := false
		for _, p := range valid {
			e := p.Entry
			name := strings.TrimSpace(e.Name)
			if name != "" {
				if i, ok := byName[name]; ok {
					existing := entries[i]
					if existing.Password == e.Password {
						res.Skipped++
						continue
					}
					if other, exists := byPassword[e.Password]; exists && other != i {
						res.Skipped++
						continue
					}
					if !overwrite {
						res.Skipped++
						res.Conflicts = append(res.Conflicts, ImportConflict{Name: name, Index: p.Index})
						continue
					}
					oldPassword := entries[i].Password
					entries[i].Password = e.Password
					entries[i].Tags = cloneTags(e.Tags)
					entries[i].Note = e.Note
					entries[i].UpdatedAt = now
					if idx, ok := byPassword[oldPassword]; ok && idx == i {
						delete(byPassword, oldPassword)
					}
					byPassword[e.Password] = i
					res.Overwritten++
					changed = true
					continue
				}
			}
			if _, exists := byPassword[e.Password]; exists {
				res.Skipped++
				continue
			}
			if len(entries) >= MaxEntries {
				return nil, ErrTooManyEntries
			}
			id, err := newID()
			if err != nil {
				return nil, err
			}
			if name == "" {
				e.Name = autoName(entries)
			}
			e.ID = id
			e.CreatedAt = now
			e.UpdatedAt = now
			e.LastUsedAt = ""
			e.UseCount = 0
			e.Source = SourceImport
			entries = append(entries, e)
			i := len(entries) - 1
			byName[e.Name] = i
			byPassword[e.Password] = i
			res.Imported++
			res.ImportedIDs = append(res.ImportedIDs, id)
			changed = true
		}
		if !changed {
			return old, nil
		}
		return encryptEntries(key, entries)
	})
	if err != nil {
		return ImportResult{}, err
	}
	res.NeedsCategory = !hadCategory && res.Imported > 0
	return res, nil
}

// Export 返回含明文密码、标签、备注与使用记录的导出文档。
func (s *Service) Export(uid string) (Export, error) {
	entries, err := s.List(uid)
	if err != nil {
		return Export{}, err
	}
	return Export{Version: exportVersion, ExportedAt: nowUTC(), Entries: entries}, nil
}

type jsonItem struct {
	Name     string             `json:"name"`
	Password string             `json:"password"`
	Tags     []string           `json:"tags"`
	Category string             `json:"category"`
	Note     string             `json:"note"`
	List     *[]json.RawMessage `json:"list"`
	Entries  *[]json.RawMessage `json:"entries"`
}

func parseJSON(data []byte) ([]Parsed, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	if trimmed[0] != '[' && trimmed[0] != '{' {
		return nil, &ParseError{Message: "JSON 顶层必须是数组或对象"}
	}
	var raw json.RawMessage = trimmed
	out := make([]Parsed, 0)
	if err := appendJSONItems(raw, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	for i := range out {
		out[i].Index = i + 1
		out[i].Entry.Source = SourceImport
	}
	return out, nil
}

func appendJSONItems(raw json.RawMessage, out *[]Parsed) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return &ParseError{Message: "导入文件为空"}
	}
	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return &ParseError{Message: "JSON 解析失败：" + err.Error()}
		}
		for _, item := range items {
			if err := appendJSONItem(item, nil, out); err != nil {
				return err
			}
		}
		return nil
	case '{':
		return appendJSONItem(trimmed, nil, out)
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return &ParseError{Message: "JSON 解析失败：" + err.Error()}
		}
		*out = append(*out, Parsed{Entry: Entry{Password: s}})
		return nil
	default:
		return &ParseError{Message: "JSON 结构不受支持：需要密码字符串、条目对象或 {category, list}"}
	}
}

func appendJSONItem(raw json.RawMessage, inheritedTags []string, out *[]Parsed) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		var password string
		if err := json.Unmarshal(trimmed, &password); err != nil {
			return &ParseError{Message: "JSON 解析失败：" + err.Error()}
		}
		*out = append(*out, Parsed{Entry: Entry{Password: password, Tags: cloneTags(inheritedTags)}})
		return nil
	}
	if trimmed[0] != '{' {
		return &ParseError{Message: "JSON 条目格式不受支持：需要字符串或对象"}
	}
	var item jsonItem
	if err := json.Unmarshal(trimmed, &item); err != nil {
		return &ParseError{Message: "JSON 解析失败：" + err.Error()}
	}
	if item.Entries != nil {
		for _, child := range *item.Entries {
			if err := appendJSONItem(child, inheritedTags, out); err != nil {
				return err
			}
		}
		return nil
	}
	if item.List != nil {
		tags := cloneTags(inheritedTags)
		if category := strings.TrimSpace(item.Category); category != "" {
			tags = []string{category}
		}
		for _, child := range *item.List {
			if err := appendJSONItem(child, tags, out); err != nil {
				return err
			}
		}
		return nil
	}
	tags := cloneTags(item.Tags)
	if len(tags) == 0 {
		if category := strings.TrimSpace(item.Category); category != "" {
			tags = []string{category}
		} else {
			tags = cloneTags(inheritedTags)
		}
	}
	*out = append(*out, Parsed{Entry: Entry{
		Name:     item.Name,
		Password: item.Password,
		Tags:     tags,
		Note:     item.Note,
	}})
	return nil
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
	passwordCol, ok := cols["password"]
	if !ok {
		return nil, &ParseError{Message: "CSV 缺少 password 列"}
	}
	nameCol, hasName := cols["name"]
	categoryCol, hasCategory := cols["category"]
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
		empty := true
		for _, field := range rec {
			if strings.TrimSpace(field) != "" {
				empty = false
				break
			}
		}
		if empty {
			continue
		}
		get := func(idx int, ok bool) string {
			if !ok || idx >= len(rec) {
				return ""
			}
			return rec[idx]
		}
		tags := splitTags(get(categoryCol, hasCategory))
		if len(tags) == 0 {
			tags = splitTags(get(tagsCol, hasTags))
		}
		out = append(out, Parsed{Index: line, Entry: Entry{
			Name:     get(nameCol, hasName),
			Password: get(passwordCol, true),
			Tags:     tags,
			Note:     get(noteCol, hasNote),
			Source:   SourceImport,
		}})
	}
	if len(out) == 0 {
		return nil, &ParseError{Message: "导入文件为空"}
	}
	return out, nil
}

// parseTXT 每行一个密码，空白行跳过。
func parseTXT(data []byte) ([]Parsed, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1<<20)

	out := make([]Parsed, 0)
	line := 0
	for sc.Scan() {
		line++
		password := strings.TrimSpace(sc.Text())
		if password == "" {
			continue
		}
		out = append(out, Parsed{Index: line, Entry: Entry{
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
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '|' || r == ';' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if tag := strings.TrimSpace(part); tag != "" {
			out = append(out, tag)
		}
	}
	return out
}

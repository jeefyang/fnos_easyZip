package job

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"easyzip/internal/extract"
)

// SPEC §9.2 要求 warnings 与 volumes.missing 是数组；空切片被序列化成 null
// 会让前端读 .length 时报错（队列页曾因此整页崩溃）。
func TestJobJSONKeepsEmptyArrays(t *testing.T) {
	j := &Job{
		ID:        "j_0123456789ABCDEFGHJKMNPQRS",
		Kind:      KindExtract,
		State:     StateQueued,
		Source:    []string{"/vol1/a.7z"},
		Warnings:  []Warning{},
		Volumes:   volumesOf(extract.Group{IsVolume: true, Total: 3, First: "/vol1/a.001"}),
		CreatedAt: time.Now().UTC(),
	}
	raw, err := json.Marshal(cloneJob(j))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"warnings":[]`) {
		t.Fatalf("warnings 必须是空数组: %s", raw)
	}
	if !strings.Contains(string(raw), `"missing":[]`) {
		t.Fatalf("missing 必须是空数组: %s", raw)
	}
}

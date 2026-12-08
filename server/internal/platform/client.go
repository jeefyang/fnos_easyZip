// Package platform 访问飞牛统一网关注册的平台 API。
//
// 平台 API 固定走本地 unix socket（.scratch/open-api.md）：
//
//	POST http://unix/api/v1/trimapp
//	Authorization: Bearer $TRIM_API_TOKEN
//
// 本包只负责传输与 JSON 解析，不做授权判断；任何错误都原样返回给调用方，
// 由 authz 统一按「失败即拒绝」处理。
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// DefaultSocket 是飞牛平台 API 的固定 socket 路径。
const DefaultSocket = "/var/run/trim_open_gateway_apiscope.socket"

// ACL 是 trim.file.checkUserACL 对一条路径的回答。
type ACL struct {
	Path      string `json:"path"`
	Readable  bool   `json:"readable"`
	Writable  bool   `json:"writable"`
	Deletable bool   `json:"deletable"`
}

// Client 是平台 API 的 HTTP 客户端。
type Client struct {
	socket  string
	token   string
	appName string
	http    *http.Client
}

var requestSeq atomic.Uint64

// NewClient 创建客户端。socket 为空时使用 DefaultSocket。
func NewClient(socket, token, appName string) *Client {
	if strings.TrimSpace(socket) == "" {
		socket = DefaultSocket
	}
	if strings.TrimSpace(appName) == "" {
		appName = "easyzip"
	}
	c := &Client{
		socket:  socket,
		token:   token,
		appName: appName,
	}
	c.http = &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", c.socket)
			},
			DisableCompression: true,
		},
	}
	return c
}

// Configured 表示是否具备调用平台 API 的必要条件。
func (c *Client) Configured() bool {
	return c != nil && strings.TrimSpace(c.socket) != "" && strings.TrimSpace(c.token) != ""
}

// CheckUserACL 批量查询 uid 对 paths 的读/写/删权限。
func (c *Client) CheckUserACL(ctx context.Context, uid int, paths []string) ([]ACL, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var out []ACL
	err := c.call(ctx, "trim.file.checkUserACL", map[string]any{
		"uid":  uid,
		"path": paths,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AccessibleFolders 返回 uid 已授权的目录。
func (c *Client) AccessibleFolders(ctx context.Context, uid int) ([]string, error) {
	var out struct {
		Paths []string `json:"paths"`
	}
	if err := c.call(ctx, "trim.file.getUserAccessibleFolders", map[string]any{"uid": uid}, &out); err != nil {
		return nil, err
	}
	return out.Paths, nil
}

type response struct {
	ReqID string          `json:"reqId"`
	Code  int             `json:"code"`
	Msg   string          `json:"msg"`
	Data  json.RawMessage `json:"data"`
}

func (c *Client) call(ctx context.Context, req string, data, out any) error {
	if !c.Configured() {
		return fmt.Errorf("platform api not configured (token missing)")
	}
	body, err := json.Marshal(map[string]any{
		"reqId":   fmt.Sprintf("easyzip-%d-%d", time.Now().UnixNano(), requestSeq.Add(1)),
		"req":     req,
		"appName": c.appName,
		"data":    data,
	})
	if err != nil {
		return fmt.Errorf("marshal platform request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/api/v1/trimapp", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build platform request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return fmt.Errorf("platform %s: %w", req, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read platform response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("platform %s: HTTP %d: %s", req, resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	var envelope response
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return fmt.Errorf("decode platform response: %w", err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("platform %s: code=%d msg=%s", req, envelope.Code, envelope.Msg)
	}
	if out == nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode platform data: %w", err)
	}
	return nil
}

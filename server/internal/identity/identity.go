// Package identity 解析飞牛统一网关注入的身份头。
//
// 安全边界（SPEC §11.1）：只有 unix socket 监听器上的 X-Trim-* 头可信。
// 本包只负责解析单次请求的头，是否可信由调用方（httpapi.Server）决定；
// uid 永远不来自 body/query，也不在这里做任何文件系统或平台 ACL 判断。
package identity

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
)

const (
	HeaderUID      = "X-Trim-Userid"
	HeaderUsername = "X-Trim-Username"
	HeaderIsAdmin  = "X-Trim-Isadmin"
)

// Identity 是一次请求的可信身份。
type Identity struct {
	UID      int
	Username string
	IsAdmin  bool
	// AdminInvalid 表示 X-Trim-Isadmin 不是严格的 true/false。
	// 按 SPEC §11.1 记 false 并写日志，不因此拒绝请求。
	AdminInvalid bool
}

// HeaderError 是身份头不合法的结果。状态码由 SPEC §11.3 区分：
// 缺失/非法 uid 为 401，多值头为 400。
type HeaderError struct {
	Status  int
	Message string
	Hint    string
}

var uidPattern = regexp.MustCompile(`^[0-9]{1,10}$`)

// ParseHeaders 解析并校验三个身份头。
// 调用方必须保证 h 来自可信的 unix socket 监听器。
func ParseHeaders(h http.Header) (Identity, *HeaderError) {
	names := []string{HeaderUID, HeaderUsername, HeaderIsAdmin}
	present := 0
	for _, name := range names {
		values := h.Values(name)
		if len(values) > 1 {
			return Identity{}, &HeaderError{
				Status:  http.StatusBadRequest,
				Message: "身份头重复",
				Hint:    "请从飞牛桌面重新打开本应用",
			}
		}
		if len(values) == 1 {
			present++
		}
	}
	if present == 0 {
		return Identity{}, &HeaderError{
			Status:  http.StatusUnauthorized,
			Message: "缺少身份信息",
			Hint:    "请从飞牛桌面打开本应用",
		}
	}
	if present != len(names) {
		return Identity{}, &HeaderError{
			Status:  http.StatusUnauthorized,
			Message: "身份信息不完整",
			Hint:    "请从飞牛桌面重新打开本应用",
		}
	}

	rawUID := h.Get(HeaderUID)
	if !uidPattern.MatchString(rawUID) {
		return Identity{}, &HeaderError{
			Status:  http.StatusUnauthorized,
			Message: "身份信息不合法",
			Hint:    "请从飞牛桌面重新打开本应用",
		}
	}
	uid64, err := strconv.ParseUint(rawUID, 10, 32)
	if err != nil {
		return Identity{}, &HeaderError{
			Status:  http.StatusUnauthorized,
			Message: "身份信息不合法",
			Hint:    "请从飞牛桌面重新打开本应用",
		}
	}

	id := Identity{
		UID:      int(uid64),
		Username: h.Get(HeaderUsername),
	}
	switch h.Get(HeaderIsAdmin) {
	case "true":
		id.IsAdmin = true
	case "false":
		id.IsAdmin = false
	default:
		id.IsAdmin = false
		id.AdminInvalid = true
	}
	return id, nil
}

type contextKey struct{}

// WithContext 把可信身份放入请求上下文。
func WithContext(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext 取出可信身份；没有身份时 ok=false。
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok
}

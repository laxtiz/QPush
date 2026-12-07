package qq

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// APIError 表示 QQ 开放平台返回的业务错误。
//
// 注意：QQ 的业务错误即使失败，HTTP 状态码也可能是 200，
// 因此必须以响应体里的 code 为准，而不是只看 HTTP 状态。
type APIError struct {
	Code    string // 业务错误码，如 "40034011"
	Message string // 错误信息，仅用于人工排查
	HTTP    int    // HTTP 状态码
	Raw     string // 原始响应体（截断后），便于排查
}

func (e *APIError) Error() string {
	if e == nil {
		return "<nil>"
	}
	msg := e.Message
	if msg == "" {
		msg = "unknown error"
	}
	if e.HTTP != 0 && e.HTTP != http.StatusOK {
		return fmt.Sprintf("qq api error: code=%s http=%d msg=%s", e.Code, e.HTTP, msg)
	}
	return fmt.Sprintf("qq api error: code=%s msg=%s", e.Code, msg)
}

// IsCode 判断是否为指定业务错误码之一。
func (e *APIError) IsCode(codes ...string) bool {
	if e == nil {
		return false
	}
	for _, c := range codes {
		if e.Code == c {
			return true
		}
	}
	return false
}

// AsAPIError 从 error 中提取 *APIError。
func AsAPIError(err error) (*APIError, bool) {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// ErrorCode 返回业务错误码；若非 APIError 则返回空串。
func ErrorCode(err error) string {
	if ae, ok := AsAPIError(err); ok {
		return ae.Code
	}
	return ""
}

// errorBody 兼容官方两种错误字段命名（code/message 与 err_code/err_msg）。
type errorBody struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	ErrCode json.RawMessage `json:"err_code"`
	ErrMsg  string          `json:"err_msg"`
}

// parseAPIError 解析响应体为 APIError；若响应表示成功则返回 nil。
func parseAPIError(httpStatus int, raw []byte) *APIError {
	var eb errorBody
	// 解析失败时仍按失败处理，避免把异常响应当成成功
	if err := json.Unmarshal(raw, &eb); err != nil {
		return &APIError{
			Code:    "",
			Message: "响应不是合法 JSON",
			HTTP:    httpStatus,
			Raw:     truncate(string(raw), 512),
		}
	}

	code := rawScalar(eb.Code)
	if code == "" || code == "0" {
		code = rawScalar(eb.ErrCode)
	}
	msg := eb.Message
	if msg == "" {
		msg = eb.ErrMsg
	}

	success := httpStatus >= 200 && httpStatus < 300 && (code == "" || code == "0")
	if success {
		return nil
	}
	return &APIError{
		Code:    code,
		Message: msg,
		HTTP:    httpStatus,
		Raw:     truncate(string(raw), 512),
	}
}

// rawScalar 把 JSON 中标量（数字或字符串）统一转成字符串。
func rawScalar(r json.RawMessage) string {
	if len(r) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(r))
	s = strings.Trim(s, `"`)
	if s == "null" {
		return ""
	}
	return s
}

// flexibleInt 兼容 "7200" 与 7200 两种写法。
func flexibleInt(r json.RawMessage) (int, error) {
	s := rawScalar(r)
	if s == "" {
		return 0, fmt.Errorf("空值")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("无法解析为整数: %q", s)
	}
	return n, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

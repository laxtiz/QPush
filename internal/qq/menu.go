package qq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// MenuItem 是单聊自定义菜单项。
type MenuItem struct {
	Name         string     `json:"name"`
	Type         string     `json:"type"` // send_message | link | menu | switch
	SendMessage  string     `json:"send_message,omitempty"`
	Link         string     `json:"link,omitempty"`
	SubMenuItems []MenuItem `json:"sub_menu_items,omitempty"`
}

// Menu 是单聊菜单配置。
type Menu struct {
	Items []MenuItem `json:"items"`
}

// PanelItem 是指令面板元素。
type PanelItem struct {
	Name      string `json:"name"`
	Desc      string `json:"desc"`
	Type      string `json:"type"` // command | link
	OnlyAdmin bool   `json:"only_admin,omitempty"`
	Link      string `json:"link,omitempty"`
}

// Panel 是指令面板。
type Panel struct {
	Items   []PanelItem `json:"items"`
	Remark  string      `json:"remark,omitempty"`
	Version int         `json:"version,omitempty"`
}

// PanelCreateRequest 是创建面板的请求体。
type PanelCreateRequest struct {
	Scope        string   `json:"scope"` // c2c | group | channel | dm
	TargetType   string   `json:"target_type,omitempty"`
	UserOpenIDs  []string `json:"user_openids,omitempty"`
	GroupOpenIDs []string `json:"group_openids,omitempty"`
	Panel        Panel    `json:"panel"`
}

// PanelRecord 是查询面板列表的返回项。
type PanelRecord struct {
	PanelID    string `json:"panel_id"`
	Scope      string `json:"scope"`
	TargetType string `json:"target_type"`
	Panel      Panel  `json:"panel"`
	Version    int    `json:"version"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// PutMenu 覆盖单聊全局自定义菜单，返回新的版本号。
func (c *Client) PutMenu(ctx context.Context, items []MenuItem) (int, error) {
	var out struct {
		Version int `json:"version"`
	}
	body := map[string]any{"menu": Menu{Items: items}}
	if err := c.doJSON(ctx, http.MethodPut, "/v2/menu", body, &out); err != nil {
		return 0, err
	}
	return out.Version, nil
}

// ListPanels 查询指定场景的指令面板。
func (c *Client) ListPanels(ctx context.Context, scope string) ([]PanelRecord, error) {
	var out struct {
		Records []PanelRecord `json:"records"`
		IsEnd   bool          `json:"is_end"`
	}
	path := "/v2/panels?scope=" + url.QueryEscape(scope) + "&limit=50"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Records, nil
}

// CreatePanel 创建指令面板，返回 panel_id。
func (c *Client) CreatePanel(ctx context.Context, req PanelCreateRequest) (string, error) {
	var out struct {
		PanelID string `json:"panel_id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/panels", req, &out); err != nil {
		return "", err
	}
	if out.PanelID == "" {
		return "", &APIError{Code: "", Message: "创建面板响应缺少 panel_id"}
	}
	return out.PanelID, nil
}

// UpdatePanel 覆盖指令面板内容，返回新版本号。
func (c *Client) UpdatePanel(ctx context.Context, panelID string, panel Panel) (int, error) {
	var out struct {
		Version int `json:"version"`
	}
	body := map[string]any{"panel": panel}
	if err := c.doJSON(ctx, http.MethodPut, "/v2/panels/"+panelID, body, &out); err != nil {
		return 0, err
	}
	return out.Version, nil
}

// doJSON 执行带鉴权的 JSON 请求；鉴权失败时刷新凭证重试一次。
func (c *Client) doJSON(ctx context.Context, method, path string, in any, out any) error {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("序列化请求体失败: %w", err)
		}
		payload = b
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tokens.Token(ctx)
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("构造请求失败: %w", err)
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "QQBot "+token)

		resp, err := c.httpc.Do(req)
		if err != nil {
			return fmt.Errorf("请求 QQ 接口失败: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("读取 QQ 响应失败: %w", readErr)
		}

		if apiErr := parseAPIError(resp.StatusCode, raw); apiErr != nil {
			if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && attempt == 0 {
				lastErr = apiErr
				c.tokens.Invalidate()
				continue
			}
			return apiErr
		}

		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return fmt.Errorf("解析 QQ 响应失败: %w", err)
			}
		}
		return nil
	}
	return lastErr
}

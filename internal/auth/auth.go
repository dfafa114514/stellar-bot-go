package auth

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Tnze/go-mc/offline"
)

const (
	LittleSkinAPI    = "https://littleskin.cn/api/yggdrasil"
	LittleSkinServer = LittleSkinAPI + "/sessionserver"
)

// Account 是进服需要的身份。
type Account struct {
	Name          string `json:"name"`
	UUID          string `json:"uuid"`
	AccessToken   string `json:"accessToken,omitempty"`
	SessionServer string `json:"sessionServer,omitempty"`
	AuthMode      string `json:"authMode"`
}

// Offline 用名字生成离线 UUID（与服务器离线模式一致）。
func Offline(name string) Account {
	id := offline.NameToUUID(name)
	return Account{Name: name, UUID: hex.EncodeToString(id[:]), AuthMode: "offline"}
}

type lsAgent struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

type lsAuthRequest struct {
	Agent       lsAgent `json:"agent"`
	Username    string  `json:"username"`
	Password    string  `json:"password"`
	RequestUser bool    `json:"requestUser"`
	ClientToken string  `json:"clientToken,omitempty"`
}

type lsProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type lsAuthResponse struct {
	AccessToken       string      `json:"accessToken"`
	ClientToken       string      `json:"clientToken"`
	SelectedProfile   *lsProfile  `json:"selectedProfile"`
	AvailableProfiles []lsProfile `json:"availableProfiles"`
}

type lsError struct {
	Error        string `json:"error"`
	ErrorMessage string `json:"errorMessage"`
}

// LittleSkin 用 LittleSkin 账号（邮箱/密码）做外置登录。
func LittleSkin(email, password string) (Account, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return Account{}, fmt.Errorf("LittleSkin 账号或密码为空")
	}
	body, _ := json.Marshal(lsAuthRequest{
		Agent:       lsAgent{Name: "Minecraft", Version: 1},
		Username:    email,
		Password:    password,
		RequestUser: true,
	})
	req, err := http.NewRequest(http.MethodPost, LittleSkinAPI+"/authserver/authenticate", bytes.NewReader(body))
	if err != nil {
		return Account{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "stellar-bot-go/1.0")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Account{}, fmt.Errorf("LittleSkin 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var e lsError
		_ = json.Unmarshal(raw, &e)
		if e.ErrorMessage != "" {
			return Account{}, fmt.Errorf("LittleSkin 登录失败: %s (%s)", e.ErrorMessage, e.Error)
		}
		return Account{}, fmt.Errorf("LittleSkin 登录失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out lsAuthResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Account{}, fmt.Errorf("LittleSkin 响应解析失败: %w", err)
	}
	profile := out.SelectedProfile
	if profile == nil && len(out.AvailableProfiles) > 0 {
		profile = &out.AvailableProfiles[0]
	}
	if profile == nil || profile.ID == "" || profile.Name == "" {
		return Account{}, fmt.Errorf("LittleSkin 账号下没有可用角色")
	}
	return Account{
		Name:          profile.Name,
		UUID:          profile.ID,
		AccessToken:   out.AccessToken,
		SessionServer: LittleSkinServer,
		AuthMode:      "littleskin",
	}, nil
}

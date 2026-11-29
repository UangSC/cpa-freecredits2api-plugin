package tests

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"cpa-freecredits2api-plugin/cpasdk/pluginabi"
	"cpa-freecredits2api-plugin/cpasdk/pluginapi"
)

func TestQwenQuotaAvailableToExistingAccountsAndHost(t *testing.T) {
	host := installFakeHost(t)
	setupTestPlugin(t)
	claims := mustMarshal(map[string]any{"iss": "qwenwork.cn", "aud": "user", "sub": "personal-user", "user_id": "personal-user", "exp": time.Now().Add(time.Hour).Unix()})
	token := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`)) + "." + base64.RawURLEncoding.EncodeToString(claims) + ".test-signature"
	credential := string(mustMarshal(map[string]any{"type": "freecredits2api", "vendor": "qwenwork", "token": token}))
	host.addAccount("personal-index", "qwenwork-personal.json", credential)
	host.setUpstream(func(method, url, _ string) fakeUpstreamResponse {
		if method != http.MethodGet {
			t.Errorf("额度查询不应修改上游状态：%s", method)
		}
		switch {
		case strings.HasSuffix(url, "/user/v2/quota"):
			return fakeUpstreamResponse{Status: 200, Body: `{"code":"ok","data":{"total":null,"used":null,"remaining":0.75,"exceeded":false}}`}
		case strings.HasSuffix(url, "/user/balance"):
			return fakeUpstreamResponse{Status: 200, Body: `{"code":"ok","data":{"balance":0.75,"freeze_credit":0}}`}
		default:
			return fakeUpstreamResponse{Status: 404, Body: `{"code":"not_found"}`}
		}
	})
	status := managementCall(t, http.MethodGet, "/status")
	var accounts struct {
		Accounts []struct {
			SupportsQuota bool   `json:"supports_quota"`
			VendorID      string `json:"vendor_id"`
			AccountTag    string `json:"account_tag"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(status.Body, &accounts); err != nil || len(accounts.Accounts) != 1 || !accounts.Accounts[0].SupportsQuota || accounts.Accounts[0].VendorID != "qwenwork" || accounts.Accounts[0].AccountTag != "个人版" {
		t.Fatalf("已有千问账号未自动具备额度查询能力：%s", status.Body)
	}
	quota := managementCallWithBody(t, http.MethodPost, "/quotas", map[string]any{"account_ids": []string{"qwenwork-personal.json"}})
	var results struct {
		Results []struct {
			OK       bool    `json:"ok"`
			Remain   float64 `json:"remain"`
			HasTotal bool    `json:"has_total"`
		} `json:"results"`
	}
	if err := json.Unmarshal(quota.Body, &results); err != nil || len(results.Results) != 1 || !results.Results[0].OK || results.Results[0].Remain != 0.75 || results.Results[0].HasTotal {
		t.Fatalf("管理接口丢失个人额度的小数或 null 语义：%s", quota.Body)
	}
	raw := callMethod(t, pluginabi.MethodQuotaFetch, map[string]any{
		"auth_id": "qwenwork-personal.json", "provider": "freecredits2api", "host_callback_id": testCallbackID,
	})
	var response pluginapi.QuotaFetchResponse
	if err := json.Unmarshal(raw, &response); err != nil || len(response.Summary) != 2 || response.Summary[0].Value != 0.75 {
		t.Fatalf("CPA 额度入口没有使用千问已保存令牌：%s", raw)
	}
}

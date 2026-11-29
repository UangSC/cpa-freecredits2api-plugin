package qwenwork

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"

	"cpa-freecredits2api-plugin/internal/auth"
	"cpa-freecredits2api-plugin/internal/core"
)

func quotaCredential(t *testing.T, enterprise bool) (*adapter, *core.Credential) {
	t.Helper()
	org, team := "", ""
	if enterprise {
		org, team = "org-1", "team-1"
	}
	token := loginTestJWT("user-1", org, team, time.Now().Add(time.Hour).Unix())
	v := Instances(core.Env{})[0].(*adapter)
	credential, err := v.Parse(credentialTestJSON(t, map[string]any{"token": token}), "qwenwork-quota.json")
	if err != nil {
		t.Fatal(err)
	}
	return v, credential
}

func TestQuotaUsesBoundIdentityAndPreservesNullableCredits(t *testing.T) {
	for _, enterprise := range []bool{false, true} {
		t.Run(map[bool]string{false: "personal", true: "enterprise"}[enterprise], func(t *testing.T) {
			v, credential := quotaCredential(t, enterprise)
			wantTag := "个人版"
			if enterprise {
				wantTag = "企业版"
			}
			if v.AccountTag(credential) != wantTag {
				t.Fatalf("账号标签与凭证身份不匹配，期待 %s", wantTag)
			}
			var paths []string
			loginTestHost(t, func(req *http.Request) loginTestResponse {
				if req.Method != http.MethodGet || req.URL.Host != "qwenwork.cn" || req.Header.Get("Authorization") != "Bearer "+credential.TokenValue() || req.Header.Get("Cookie") != "" {
					t.Fatal("额度查询应只使用绑定凭证的 Bearer Token")
				}
				paths = append(paths, req.URL.Path)
				var payload any
				switch req.URL.Path {
				case "/user/v2/quota":
					quota := map[string]any{"total": nil, "used": nil, "remaining": 0.75}
					if enterprise {
						quota = map[string]any{"total": 25000, "used": 11617.1094, "remaining": 13382.8906, "org": map[string]any{"remaining": 17315.4946}}
					}
					payload = map[string]any{"code": "ok", "data": quota}
				case "/user/balance":
					payload = map[string]any{"code": "ok", "data": map[string]any{"balance": 0.75, "freeze_credit": 0}}
					if enterprise {
						payload = map[string]any{"code": "ok", "data": map[string]any{"balance": 14000.1234, "freeze_credit": 1.25}}
					}
				case "/biz/user/v1/settings/enterprise/quota":
					payload = map[string]any{"user_id": "user-1", "org_id": "org-1", "team_id": "team-1", "allowance": 250000000, "used": 116171094, "next_used_reset_at": "2026-12-01T16:00:00Z"}
				default:
					t.Fatalf("unexpected quota path %s", req.URL.Path)
				}
				return loginTestResponse{payload: payload}
			})
			response, err := v.Quota(context.Background(), credential)
			if err != nil {
				t.Fatal(err)
			}
			totals := auth.Totals(response)
			metrics := map[string]float64{}
			for _, metric := range response.Summary {
				metrics[metric.Key] = metric.Value
			}
			if enterprise {
				if totals.Remaining != 13382.8906 || totals.Total != 25000 || !totals.HasTotal || metrics["credit_used"] != 11617.1094 || metrics["organization_remaining"] != 17315.4946 || metrics["wallet_balance"] != 14000.1234 || metrics["frozen_credits"] != 1.25 {
					t.Fatalf("企业配额单位或余量不符：%+v / %v", totals, metrics)
				}
				if len(response.Groups) != 1 || response.Groups[0].Buckets[0].ResetTime != "2026-12-01T16:00:00Z" {
					t.Fatal("企业重置时间缺失")
				}
			} else {
				if totals.Remaining != 0.75 || totals.HasTotal || len(response.Summary) != 2 || len(response.Groups) != 0 {
					t.Fatalf("个人配额不能把 null 当成零或截断小数：%+v / %v", totals, metrics)
				}
				if !reflect.DeepEqual(paths, []string{"/user/v2/quota", "/user/balance"}) {
					t.Fatalf("个人账号不应访问企业接口：%v", paths)
				}
			}
		})
	}
}

func TestQuotaRejectsMalformedOrWrongIdentityAndKeepsAuthErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       string
		status     int
		payload    any
		wantStatus int
	}{
		{"missing remaining", "/user/v2/quota", 200, map[string]any{"total": 100}, 502},
		{"null remaining", "/user/v2/quota", 200, map[string]any{"remaining": nil}, 502},
		{"string remaining", "/user/v2/quota", 200, map[string]any{"remaining": "100"}, 502},
		{"negative remaining", "/user/v2/quota", 200, map[string]any{"remaining": -1}, 502},
		{"expired token", "/user/v2/quota", 401, map[string]any{"code": "unauthorized"}, 401},
		{"balance expired token", "/user/balance", 401, map[string]any{"code": "unauthorized"}, 401},
		{"quota rate limit", "/user/v2/quota", 429, map[string]any{"code": "rate_limit"}, 429},
		{"wrong enterprise", "/biz/user/v1/settings/enterprise/quota", 200, map[string]any{"user_id": "user-1", "org_id": "other", "team_id": "team-1"}, 403},
		{"malformed reset", "/biz/user/v1/settings/enterprise/quota", 200, map[string]any{"user_id": "user-1", "org_id": "org-1", "team_id": "team-1", "next_used_reset_at": "not-a-date"}, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, credential := quotaCredential(t, true)
			loginTestHost(t, func(req *http.Request) loginTestResponse {
				if req.URL.Path == tc.path {
					return loginTestResponse{status: tc.status, payload: tc.payload}
				}
				return loginTestResponse{payload: map[string]any{"remaining": 100, "balance": 100}}
			})
			_, err := v.Quota(context.Background(), credential)
			failure, ok := core.ToPluginError(err).(*core.PluginError)
			if !ok || failure.HTTPStatus != tc.wantStatus {
				t.Fatalf("expected HTTP %d, got %v", tc.wantStatus, err)
			}
		})
	}
}

func TestQuotaAllowsMissingSupplementalPermissions(t *testing.T) {
	v, credential := quotaCredential(t, true)
	loginTestHost(t, func(req *http.Request) loginTestResponse {
		if req.URL.Path == "/user/v2/quota" {
			return loginTestResponse{payload: map[string]any{"remaining": 0, "total": 100, "used": 100}}
		}
		return loginTestResponse{status: http.StatusForbidden, payload: map[string]any{"code": "forbidden"}}
	})
	response, err := v.Quota(context.Background(), credential)
	if err != nil || response == nil || len(response.Summary) != 3 || len(response.Groups) != 0 {
		t.Fatalf("补充接口无权限应保留有效主配额：%+v / %v", response, err)
	}
}

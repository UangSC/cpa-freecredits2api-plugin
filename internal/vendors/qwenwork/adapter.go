package qwenwork

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"cpa-freecredits2api-plugin/cpasdk/pluginapi"
	"cpa-freecredits2api-plugin/internal/core"
)

type adapter struct {
	*core.NativeAdapter[*Credential]
	credentialMu sync.RWMutex
	modelMu      sync.RWMutex
	modelModes   map[string]string
	modelsByMode map[string]Model
	credits      core.CreditTable
}

func Instances(env core.Env) []core.Vendor {
	v := &adapter{modelModes: make(map[string]string), modelsByMode: make(map[string]Model)}
	v.NativeAdapter = core.NewNativeAdapter(core.NativeSpec[*Credential]{
		Meta: core.Meta{VendorID: vendorID, VendorName: "千问办公", VendorRegion: "cn"}, Env: env,
		Extract: func(credential *core.Credential) (*Credential, bool) {
			native, ok := credential.Native.(*Credential)
			return native, ok
		},
		ParseSeed: func(raw []byte, fileName string) (core.CredentialSeed, *Credential, error) {
			native, err := ParseCredential(raw)
			if err != nil {
				return core.CredentialSeed{}, nil, err
			}
			return core.CredentialSeed{VendorID: vendorID, Region: "cn", Label: native.Label, UID: native.UserID,
				FileID: core.FileIDFromFileName(fileName), Token: native.Token, RefreshToken: native.RefreshToken, ExpiresAt: native.ExpiresAt, AuthMode: "oauth"}, native, nil
		},
		RefreshNative: func(ctx context.Context, credential *Credential) (core.NativeRefresh[*Credential], error) {
			updated, changed, err := RefreshCredential(ctx, credential)
			if err != nil {
				return core.NativeRefresh[*Credential]{}, err
			}
			return core.NativeRefresh[*Credential]{Native: updated, Token: updated.Token, RefreshToken: updated.RefreshToken, ExpiresAt: updated.ExpiresAt, Changed: changed}, nil
		}, MergeNative: mergeStorage,
	})
	return []core.Vendor{v}
}

func (v *adapter) Match(fileName, provider string, raw map[string]any) bool {
	if provider != "" && provider != core.ProviderKey {
		return false
	}
	for _, key := range []string{"type", "provider"} {
		if declared := stringIn(raw, key); declared != "" && declared != core.ProviderKey {
			return false
		}
	}
	if declared := stringIn(raw, "vendor"); declared != "" {
		return declared == vendorID
	}
	if strings.HasPrefix(strings.ToLower(fileName), vendorID+"-") {
		return true
	}
	_, err := tokenClaims(stringIn(raw, "token", "access_token", "accessToken"))
	return err == nil
}

func (v *adapter) Native(credential *core.Credential) (*Credential, error) {
	v.credentialMu.RLock()
	defer v.credentialMu.RUnlock()
	return v.NativeAdapter.Native(credential)
}

func (v *adapter) Refresh(ctx context.Context, credential *core.Credential) (*core.Credential, bool, error) {
	v.credentialMu.Lock()
	defer v.credentialMu.Unlock()
	return v.NativeAdapter.Refresh(ctx, credential)
}

func (v *adapter) MergeStorageJSON(original []byte, credential *core.Credential) ([]byte, error) {
	v.credentialMu.RLock()
	defer v.credentialMu.RUnlock()
	return v.NativeAdapter.MergeStorageJSON(original, credential)
}

func (v *adapter) AccountTag(credential *core.Credential) string {
	native, err := v.Native(credential)
	if err != nil {
		return ""
	}
	return native.IdentityTag()
}

// quotaUsage 的可空数值保留个人版「没有总额、已用量」的含义。
// /user/v2/quota 已使用展示积分单位，不能套用企业配额原始接口的万倍计量。
type quotaUsage struct {
	Total     *float64 `json:"total"`
	Used      *float64 `json:"used"`
	Remaining *float64 `json:"remaining"`
	Org       *struct {
		Remaining *float64 `json:"remaining"`
	} `json:"org"`
}

// Quota 自动复用登录或导入的个人/企业 JWT，续期交给共用查询重试流程。
func (v *adapter) Quota(ctx context.Context, credential *core.Credential) (*pluginapi.QuotaFetchResponse, error) {
	native, err := v.Native(credential)
	if err != nil {
		return nil, err
	}
	data, err := qwenJSON(ctx, http.MethodGet, "/user/v2/quota", nil, native)
	if err != nil {
		return nil, err
	}
	var usage quotaUsage
	if json.Unmarshal(data, &usage) != nil || usage.Remaining == nil || *usage.Remaining < 0 {
		return nil, invalidQuotaResponse()
	}
	response := &pluginapi.QuotaFetchResponse{
		Summary: []pluginapi.QuotaMetric{{Key: "credit_remain", Label: "剩余积分", Value: *usage.Remaining, Unit: "积分"}},
	}
	if usage.Total != nil && *usage.Total >= 0 {
		response.Summary = append(response.Summary, pluginapi.QuotaMetric{Key: "credit_total", Label: "总积分配额", Value: *usage.Total, Unit: "积分"})
	}
	if usage.Used != nil && *usage.Used >= 0 {
		response.Summary = append(response.Summary, pluginapi.QuotaMetric{Key: "credit_used", Label: "已用积分", Value: *usage.Used, Unit: "积分"})
	}
	if native.OrgID != "" && usage.Org != nil && usage.Org.Remaining != nil && *usage.Org.Remaining >= 0 {
		response.Summary = append(response.Summary, pluginapi.QuotaMetric{Key: "organization_remaining", Label: "组织剩余积分", Value: *usage.Org.Remaining, Unit: "积分"})
	}
	var balance struct {
		Balance *float64 `json:"balance"`
		Frozen  *float64 `json:"freeze_credit"`
	}
	if found, err := optionalQuotaJSON(ctx, "/user/balance", native, &balance); err != nil {
		return nil, err
	} else if found {
		if balance.Balance == nil || *balance.Balance < 0 || (balance.Frozen != nil && *balance.Frozen < 0) {
			return nil, invalidQuotaResponse()
		}
		// 配额限制后的剩余和钱包余额可能不同，分别展示，主余量沿用 /user/v2/quota。
		if *balance.Balance != *usage.Remaining {
			response.Summary = append(response.Summary, pluginapi.QuotaMetric{Key: "wallet_balance", Label: "账户积分余额", Value: *balance.Balance, Unit: "积分"})
		}
		if balance.Frozen != nil {
			response.Summary = append(response.Summary, pluginapi.QuotaMetric{Key: "frozen_credits", Label: "冻结积分", Value: *balance.Frozen, Unit: "积分"})
		}
	}
	if native.OrgID != "" {
		if err := addEnterpriseQuota(ctx, native, response); err != nil {
			return nil, err
		}
	}
	return response, nil
}

// 部分账号无补充明细权限；主额度仍可用。401 保留给外层触发令牌续期，
// 网络和限流错误也照常上报，由共用缓存机制标注非实时读数。
func optionalQuotaJSON(ctx context.Context, path string, credential *Credential, result any) (bool, error) {
	data, err := qwenJSON(ctx, http.MethodGet, path, nil, credential)
	if err != nil {
		failure, ok := core.ToPluginError(err).(*core.PluginError)
		if ok && (failure.HTTPStatus == http.StatusForbidden || failure.HTTPStatus == http.StatusNotFound) {
			return false, nil
		}
		return false, err
	}
	if json.Unmarshal(data, result) != nil {
		return false, invalidQuotaResponse()
	}
	return true, nil
}

func addEnterpriseQuota(ctx context.Context, credential *Credential, response *pluginapi.QuotaFetchResponse) error {
	var details struct {
		UserID    string `json:"user_id"`
		OrgID     string `json:"org_id"`
		TeamID    string `json:"team_id"`
		NextReset string `json:"next_used_reset_at"`
	}
	found, err := optionalQuotaJSON(ctx, "/biz/user/v1/settings/enterprise/quota", credential, &details)
	if err != nil || !found {
		return err
	}
	if details.UserID != credential.UserID || details.OrgID != credential.OrgID || details.TeamID != credential.TeamID {
		return core.NewPluginError("quota_identity_mismatch", "千问企业额度响应与当前凭证身份不一致", http.StatusForbidden)
	}
	if details.NextReset != "" {
		reset, err := time.Parse(time.RFC3339, details.NextReset)
		if err != nil {
			return invalidQuotaResponse()
		}
		bucket := pluginapi.QuotaBucket{Window: "成员积分配额", ResetTime: reset.UTC().Format(time.RFC3339)}
		// 已归一的主接口同时提供 total 与 remaining 时才能绘制比例。
		for _, metric := range response.Summary {
			if metric.Key == "credit_total" && metric.Value > 0 {
				bucket.RemainingFraction = core.ClampFraction(response.Summary[0].Value / metric.Value)
			}
		}
		bucket.Description = "成员积分配额下次重置 " + bucket.ResetTime
		response.Groups = append(response.Groups, pluginapi.QuotaGroup{DisplayName: "企业积分配额", Buckets: []pluginapi.QuotaBucket{bucket}})
	}
	return nil
}

func invalidQuotaResponse() error {
	return core.NewPluginError("quota_response_invalid", "千问办公额度响应缺少有效字段或格式不正确", http.StatusBadGateway)
}

var _ core.QuotaProvider = (*adapter)(nil)

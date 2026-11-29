package raccoon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cpa-freecredits2api-plugin/internal/core"
	"cpa-freecredits2api-plugin/internal/hostbridge/hostbridgetest"
)

func TestDailyLogin(t *testing.T) {
	for _, tc := range []struct {
		name, org, body string
		status          int
		credit          int64
		wantErr         bool
	}{
		{"每日积分", "", `{"code":0,"data":{"point_grant_popups":[{"source":"daily","points":300}]}}`, 200, 300, false},
		{"混合奖励只记每日积分", "", `{"code":0,"data":{"point_grant_popups":[{"source":"daily","points":150},{"source":"daily","points":150},{"source":"monthly","points":5000},{"source":"desktop_login","points":3000}]}}`, 200, 300, false},
		{"无弹窗不虚报300积分", "personal", `{"code":0,"data":{"available_points":1234}}`, 200, 0, false},
		{"企业身份", "org-1", `{"code":0,"data":{}}`, 200, 0, false},
		{"业务失败", "", `{"code":14018,"message":"积分不足"}`, 200, 0, true},
		{"过期凭证", "", `{"message":"unauthorized"}`, 401, 0, true},
		{"限流", "", `{"message":"too many requests"}`, 429, 0, true},
		{"空资料", "", `{"code":0,"data":null}`, 200, 0, true},
		{"缺失资料", "", `{"code":0}`, 200, 0, true},
		{"缺失状态码", "", `{"data":{}}`, 200, 0, true},
		{"响应损坏", "", `{"code":`, 200, 0, true},
		{"弹窗损坏", "", `{"code":0,"data":{"point_grant_popups":"invalid"}}`, 200, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostbridgetest.UseLoopbackHost(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wantPath := "/api/web/office/v3/setting_info"
				wantOrg := ""
				if tc.org != "" && tc.org != "personal" {
					wantPath = "/api/web/org/user/office/v1/setting_info"
					wantOrg = tc.org
				}
				if r.Method != http.MethodGet || r.URL.Path != wantPath || r.Header.Get("X-Org-Code") != wantOrg || r.Header.Get("Authorization") != "Bearer tok" {
					t.Errorf("每日登录请求不符合官方协议: %s %s org=%q", r.Method, r.URL.Path, r.Header.Get("X-Org-Code"))
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			v := Instances(core.Env{})[0].(*adapter)
			v.Configure(core.Settings{}, map[string]string{"raccoon_origin": server.URL + "/"})
			cred := &core.Credential{Native: &Credential{AccessToken: "tok", OfficeIdentity: tc.org}}
			if !core.SupportsCheckinFor(v, cred) {
				t.Fatal("每日登录必须能被自动签到排程发现")
			}
			result, err := v.Checkin(context.Background(), cred)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Checkin result=%+v err=%v", result, err)
			}
			if tc.wantErr {
				return
			}
			if result.Credit != tc.credit || result.Already || result.NotRecorded {
				t.Fatalf("每日登录结果错误: %+v", result)
			}
			if tc.credit == 0 && strings.Contains(result.Message, "到账") {
				t.Fatalf("无弹窗不能声称积分到账: %+v", result)
			}
		})
	}
}

func TestDailyLoginDoesNotReplaceDesktopGrant(t *testing.T) {
	hostbridgetest.UseLoopbackHost(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != DesktopBasePath+PointsGrantPath {
			t.Errorf("一次性奖励仍应走原接口: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"granted":false}}`))
	}))
	defer server.Close()
	v := Instances(core.Env{})[0].(*adapter)
	v.Configure(core.Settings{}, map[string]string{"raccoon_origin": server.URL})
	rows := v.RunAllTasks(context.Background(), &core.Credential{Native: &Credential{AccessToken: "tok"}})
	if len(rows) != 1 || rows[0].Status != core.AutoStatusSkipped {
		t.Fatalf("一次性奖励重复领取应跳过: %+v", rows)
	}
}

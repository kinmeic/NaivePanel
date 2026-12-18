package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kinmeic/NaivePanel/internal/sites"
)

func TestMaintenancePageAndGuards(t *testing.T) {
	s, err := New(testConfig(t), "test")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, authenticatedRequest(t, s, "GET", "/maintenance", nil))
	for _, want := range []string{"系统运维", `href="/manage-test/maintenance" class="active"`, "/static/maintenance.js", "初始化环境", "检测更新", "安装升级", "重启所选服务", "重启系统"} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s: %s", want, w.Body.String())
		}
	}
	for _, action := range []string{"install", "upgrade", "services", "reboot", "invalid"} {
		path := "/maintenance/" + action
		r := httptest.NewRequest("POST", s.Cfg.BasePath+path, nil)
		r.Header.Set(sites.ProxyTokenHeader, s.Cfg.ProxyToken)
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 303 {
			t.Fatal(action, w.Code)
		}
		r = authenticatedRequest(t, s, "POST", path, nil)
		r.Body = http.NoBody
		r.ContentLength = 0
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(action, w.Code)
		}
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, authenticatedRequest(t, s, "POST", path, nil))
		want := 400
		if action == "invalid" {
			want = 404
		}
		if w.Code != want {
			t.Fatal(action, w.Code)
		}
	}
}

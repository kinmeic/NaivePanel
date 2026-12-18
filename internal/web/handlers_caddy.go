package web

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/kinmeic/NaivePanel/internal/caddymgr"
	"github.com/kinmeic/NaivePanel/internal/sysd"
)

// caddyPageData feeds the Caddy service page.
type caddyPageData struct {
	Active                  bool
	Enabled                 bool
	ForwardProxyInstalled   bool
	ForwardProxyDetectError string
	LogLines                int
	LogContent              string
	LogError                string
}

type caddyConfigPageData struct {
	Config      string
	Error       string
	Notice      string
	ActiveTab   string
	Imports     []caddymgr.ImportedFile
	Edits       string
	ImportError string
}

func (s *Server) caddyData(r *http.Request) caddyPageData {
	lines, content, logError := readServiceLog(r, "caddy")
	forwardProxyInstalled, forwardProxyErr := s.Caddy.ForwardProxyInstalled()
	data := caddyPageData{
		Active:     sysd.IsActive("caddy"),
		Enabled:    sysd.IsEnabled("caddy"),
		LogLines:   lines,
		LogContent: content,
		LogError:   logError,
	}
	data.ForwardProxyInstalled = forwardProxyInstalled
	if forwardProxyErr != nil {
		data.ForwardProxyDetectError = forwardProxyErr.Error()
	}
	return data
}

// handleCaddy renders service controls. Configuration editing lives on a
// separate page so the service page stays focused on runtime operations.
func (s *Server) handleCaddy(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "caddy", "Caddy", s.caddyData(r))
}

func (s *Server) loadCaddyImports(data *caddyConfigPageData, main []byte) {
	files, err := s.Caddy.ReadImports(main)
	if err != nil {
		data.ImportError = "无法读取导入的站点配置：" + err.Error()
	}
	data.Imports = files
}

// handleCaddyConfigGET renders the live main Caddyfile in the structured/Raw editor.
func (s *Server) handleCaddyConfigGET(w http.ResponseWriter, r *http.Request) {
	content, err := s.Caddy.ReadConfig()
	data := caddyConfigPageData{Config: string(content), ActiveTab: "base"}
	if err != nil {
		data.Error = err.Error()
	} else {
		s.loadCaddyImports(&data, content)
	}
	s.render(w, r, "caddy_config", "Caddy 配置", data)
}

// handleCaddyConfigPOST formats, validates or saves the submitted Caddyfile.
func (s *Server) handleCaddyConfigPOST(w http.ResponseWriter, r *http.Request) {
	content := r.FormValue("config")
	activeTab := r.FormValue("editor_tab")
	if activeTab != "base" && activeTab != "sites" && activeTab != "raw" {
		activeTab = "raw"
	}
	data := caddyConfigPageData{Config: content, ActiveTab: activeTab}

	s.caddyMu.Lock()
	defer s.caddyMu.Unlock()
	data.Edits = r.FormValue("imports")
	var edits []caddymgr.ImportedFile
	if data.Edits != "" && json.Unmarshal([]byte(data.Edits), &edits) != nil {
		data.Error = "导入站点数据无效"
		data.Edits = ""
		s.render(w, r, "caddy_config", "Caddy 配置", data)
		return
	}
	switch r.FormValue("action") {
	case "format":
		formatted, err := s.Caddy.FormatConfig([]byte(content))
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Config = string(formatted)
			data.Notice = "格式化完成，尚未保存。"
		}
	case "validate":
		if err := s.Caddy.ValidateConfig([]byte(content), edits...); err != nil {
			data.Error = err.Error()
		} else {
			data.Notice = "配置检查通过，尚未保存。"
		}
	case "save":
		if err := s.Caddy.SaveConfig([]byte(content), edits...); err != nil {
			data.Error = err.Error()
		} else {
			s.setFlash(w, "Caddyfile 已校验、备份并保存；需要时请重载配置")
			s.redirect(w, r, "/caddy")
			return
		}
	default:
		data.Error = "未知操作"
	}
	main, err := s.Caddy.ReadConfig()
	if err == nil {
		s.loadCaddyImports(&data, main)
	}
	s.render(w, r, "caddy_config", "Caddy 配置", data)
}

// handleCaddyService starts/stops/restarts caddy.service or changes autostart.
func (s *Server) handleCaddyService(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("action")
	if action != "start" && action != "stop" && action != "restart" &&
		action != "enable" && action != "disable" {
		s.setFlash(w, "未知操作")
		s.redirect(w, r, "/caddy")
		return
	}
	if action == "restart" {
		// The POST itself is travelling through Caddy. Return an operation ID
		// first, then wait briefly before restarting so the proxy can finish the
		// response and the browser never lands on a broken POST URL.
		operation, _, err := s.beginServiceRestart("caddy", "Caddy", 1200*time.Millisecond)
		if err != nil {
			s.setFlash(w, "无法提交 Caddy 重启请求："+err.Error())
			s.redirect(w, r, "/caddy")
			return
		}
		s.respondServiceOperation(w, r, operation, "/caddy")
		return
	}
	s.caddyMu.Lock()
	defer s.caddyMu.Unlock()
	if err := sysd.Action(action, "caddy"); err != nil {
		s.setFlash(w, "执行失败: "+err.Error())
	} else {
		switch action {
		case "enable":
			s.setFlash(w, "Caddy 已开启开机自启")
		case "disable":
			s.setFlash(w, "Caddy 已关闭开机自启（当前服务不会停止）")
		default:
			if action == "start" {
				s.setFlash(w, "Caddy 已启动")
			} else {
				s.setFlash(w, "Caddy 已停止")
			}
		}
	}
	s.redirect(w, r, "/caddy")
}

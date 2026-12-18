package web

import (
	"encoding/json"
	"net/http"

	"github.com/kinmeic/NaivePanel/internal/maintenance"
)

func (s *Server) handleMaintenance(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "maintenance", "系统运维", nil)
}

func (s *Server) handleMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	state, err := maintenance.Status()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(state)
}

func (s *Server) handleMaintenanceStart(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "install", "upgrade", "services", "reboot":
		if r.PostFormValue("confirm") != action {
			http.Error(w, "请确认本次操作", http.StatusBadRequest)
			return
		}
	case "preview", "scan":
	default:
		http.NotFound(w, r)
		return
	}
	if err := maintenance.Start(action, r.PostFormValue("source"), r.PostForm["chosen"]); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

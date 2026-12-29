package api

import (
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
	"plc-sim-platform/server/internal/model"
	"plc-sim-platform/server/internal/sensorhub"
	"plc-sim-platform/server/internal/session"
	"plc-sim-platform/server/internal/store"
	"plc-sim-platform/server/internal/tcpserver"
	"plc-sim-platform/server/internal/webui"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type Server struct {
	st      *store.Store
	mgr     *session.Manager
	tcpGw   *tcpserver.Gateway
	webDir  string
	bridgeP string
	mux     *http.ServeMux
}

func New(st *store.Store, mgr *session.Manager, tcpGw *tcpserver.Gateway, webDir, bridgePath string) *Server {
	s := &Server{
		st:      st,
		mgr:     mgr,
		tcpGw:   tcpGw,
		webDir:  webDir,
		bridgeP: bridgePath,
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"tcpGw":   s.tcpGw.Status(),
			"session": s.mgr.Summary(),
		})
	})

	s.mux.HandleFunc("/api/sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.mgr.Summary())
	})

	s.mux.HandleFunc("/api/models", func(w http.ResponseWriter, _ *http.Request) {
		list, err := s.st.ListModels()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": list})
	})

	s.mux.HandleFunc("/api/layout", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			doc, err := s.st.LoadLayout()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, doc)
		case http.MethodPut, http.MethodPost:
			var doc model.LayoutDoc
			if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := s.st.SaveLayout(doc); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		}
	})

	s.mux.HandleFunc("/api/io-profiles", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := s.st.ListIOProfiles()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"profiles": list})
		case http.MethodPost, http.MethodPut:
			var prof model.IOProfile
			if err := json.NewDecoder(r.Body).Decode(&prof); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := s.st.SaveIOProfile(prof); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": prof})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		}
	})

	s.mux.HandleFunc("/api/templates", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			all := append(sensorhub.BuiltinTemplates(), s.st.LoadCustomTemplates()...)
			writeJSON(w, http.StatusOK, map[string]any{"templates": all})
		case http.MethodPost:
			var tpl model.SensorTemplate
			if err := json.NewDecoder(r.Body).Decode(&tpl); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if tpl.ID == "" || len(tpl.Sensors) == 0 {
				writeErr(w, http.StatusBadRequest, "模板需要包含 id 和 sensors")
				return
			}
			custom := s.st.LoadCustomTemplates()
			replaced := false
			for i := range custom {
				if custom[i].ID == tpl.ID {
					custom[i] = tpl
					replaced = true
					break
				}
			}
			if !replaced {
				custom = append(custom, tpl)
			}
			if err := s.st.SaveCustomTemplates(custom); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": tpl})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		}
	})

	s.mux.HandleFunc("/api/logs", func(w http.ResponseWriter, r *http.Request) {
		sessID := r.URL.Query().Get("session")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		sess := s.mgr.GetOrCreate(sessID)
		writeJSON(w, http.StatusOK, map[string]any{"logs": sess.Sensors().Logs(limit)})
	})

	s.mux.HandleFunc("/api/downloads/plc-bridge.exe", func(w http.ResponseWriter, r *http.Request) {
		if s.bridgeP == "" {
			writeErr(w, http.StatusNotFound, "未找到 plc-bridge.exe 产物")
			return
		}
		if _, err := os.Stat(s.bridgeP); err != nil {
			writeErr(w, http.StatusNotFound, "未找到 plc-bridge.exe 文件")
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="plc-bridge.exe"`)
		http.ServeFile(w, r, s.bridgeP)
	})

	s.mux.HandleFunc("/api/sim-ws", s.handleSimWS)
	s.mux.HandleFunc("/api/bridge-ws", s.handleBridgeWS)

	// 磁盘上的模型目录 /models/*
	modelsHandler := http.StripPrefix("/models/", http.FileServer(http.Dir(s.st.ModelsDir())))
	s.mux.Handle("/models/", modelsHandler)

	// 前端静态文件（支持 -web-dir 覆盖，默认使用 go:embed）
	var staticFS fs.FS
	if s.webDir != "" {
		staticFS = os.DirFS(s.webDir)
	} else {
		embedded, err := webui.Dist()
		if err != nil {
			log.Printf("embed webui error: %v", err)
		}
		staticFS = embedded
	}
	fileSrv := http.FileServer(http.FS(staticFS))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
		if clean == "" {
			clean = "index.html"
		}
		if info, err := fs.Stat(staticFS, clean); err == nil && !info.IsDir() {
			fileSrv.ServeHTTP(w, r)
			return
		}
		// SPA history fallback
		indexBytes, err := fs.ReadFile(staticFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}

type wsClientCmd struct {
	Type    string         `json:"type"`
	Payload map[string]any `json:"payload"`
}

func (s *Server) handleSimWS(w http.ResponseWriter, r *http.Request) {
	sessID := strings.TrimSpace(r.URL.Query().Get("session"))
	if sessID == "" {
		sessID = "default"
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	sess := s.mgr.GetOrCreate(sessID)
	ch, unsub := sess.Subscribe()
	defer func() {
		unsub()
		// 退出最后一个标签页连接/刷新时复位全部模块与传感器为停止态
		if sess.SubscriberCount() == 0 {
			sess.DisableAllActive()
		}
	}()

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}

	// 首帧立即下发完整快照
	_ = sendJSON(map[string]any{"type": "snapshot", "payload": sess.Snapshot()})

	done := make(chan struct{})
	go func() {
		defer close(done)
		for snap := range ch {
			if err := sendJSON(map[string]any{"type": "snapshot", "payload": snap}); err != nil {
				return
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var cmd wsClientCmd
		if err := json.Unmarshal(data, &cmd); err != nil {
			_ = sendJSON(map[string]any{"type": "error", "message": "无效指令格式"})
			continue
		}
		if err := s.dispatchCmd(sess, cmd); err != nil {
			_ = sendJSON(map[string]any{"type": "error", "cmd": cmd.Type, "message": err.Error()})
		} else {
			_ = sendJSON(map[string]any{"type": "ack", "cmd": cmd.Type})
		}
	}
	<-done
}

func (s *Server) dispatchCmd(sess *session.SimSession, cmd wsClientCmd) error {
	p := cmd.Payload
	if p == nil {
		p = map[string]any{}
	}
	switch cmd.Type {
	case "write_output":
		return sess.WriteOutput(strOf(p["tagId"]), p["value"])
	case "force_tag":
		locked, _ := p["locked"].(bool)
		return sess.ForceTag(strOf(p["tagId"]), p["value"], locked)
	case "set_preset":
		return sess.SetPreset(strOf(p["preset"]))
	case "switch_controller":
		raw, _ := json.Marshal(p)
		var cfg model.ControllerConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return err
		}
		return sess.SwitchController(cfg, func(key string) error {
			return s.mgr.AcquireLease(key, sess.ID)
		})
	case "set_feedback":
		en, _ := p["enabled"].(bool)
		sess.SetFeedback(en, strOf(p["feedbackMode"]))
		return nil
	case "apply_profile":
		prof, err := s.st.LoadIOProfile(strOf(p["profileId"]))
		if err != nil {
			return err
		}
		sess.ApplyProfile(prof)
		return nil
	case "set_module_enabled":
		en, _ := p["enabled"].(bool)
		return sess.SetModuleEnabled(strOf(p["module"]), en)
	case "update_tag_mappings":
		raw, _ := json.Marshal(p["overrides"])
		var patches map[string]model.TagAddrPatch
		if err := json.Unmarshal(raw, &patches); err != nil {
			return err
		}
		sess.UpdateTagMappings(strOf(p["profileId"]), patches)
		return nil
	case "update_sensor_binding":
		raw, _ := json.Marshal(p)
		var patch model.SensorBindingPatch
		if err := json.Unmarshal(raw, &patch); err != nil {
			return err
		}
		return sess.UpdateSensorBinding(strOf(p["id"]), patch)
	case "sync_overrides":
		rawTags, _ := json.Marshal(p["tagOverrides"])
		var tagOv map[string]map[string]model.TagAddrPatch
		_ = json.Unmarshal(rawTags, &tagOv)
		rawSensors, _ := json.Marshal(p["sensorOverrides"])
		var sensOv map[string]model.SensorBindingPatch
		_ = json.Unmarshal(rawSensors, &sensOv)
		sess.SyncOverrides(strOf(p["profileId"]), tagOv, sensOv)
		return nil
	case "plant_action":
		return sess.HandlePlantAction(strOf(p["action"]), p)
	case "sensor_set_value":
		sd, err := sess.Sensors().SetValue("ui", strOf(p["id"]), p["value"])
		if err != nil {
			return err
		}
		if sd.Enabled && sd.LinkTagID != "" {
			switch sd.ID {
			case "safety_curtain":
				_ = sess.HandlePlantAction("curtain_trip", map[string]any{"value": sd.Value})
			case "slot_photo_switch":
				_ = sess.HandlePlantAction("slot_photo", map[string]any{"value": sd.Value})
			case "limit_switch_mod":
				_ = sess.HandlePlantAction("limit_sw", map[string]any{"value": sd.Value})
			}
		}
		return nil
	case "sensor_set_mode":
		var params *model.SensorModeParams
		if rawParams, ok := p["params"]; ok && rawParams != nil {
			b, _ := json.Marshal(rawParams)
			var mp model.SensorModeParams
			if json.Unmarshal(b, &mp) == nil {
				params = &mp
			}
		}
		_, err := sess.Sensors().SetMode("ui", strOf(p["id"]), strOf(p["mode"]), params)
		return err
	case "sensor_set_enabled":
		en, _ := p["enabled"].(bool)
		_, err := sess.Sensors().SetEnabled("ui", strOf(p["id"]), en)
		return err
	case "sensor_apply_template":
		raw, _ := json.Marshal(p["template"])
		var tpl model.SensorTemplate
		if err := json.Unmarshal(raw, &tpl); err != nil {
			return err
		}
		return sess.Sensors().ApplyTemplate("ui", tpl)
	case "clear_logs":
		sess.Sensors().ClearLogs()
		return nil
	default:
		return nil
	}
}

func (s *Server) handleBridgeWS(w http.ResponseWriter, r *http.Request) {
	sessID := strings.TrimSpace(r.URL.Query().Get("session"))
	if sessID == "" {
		sessID = "default"
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sess := s.mgr.GetOrCreate(sessID)
	_ = sess.AttachBridge(conn)
	log.Printf("[bridge-ws] attached session=%s remote=%s", sessID, r.RemoteAddr)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

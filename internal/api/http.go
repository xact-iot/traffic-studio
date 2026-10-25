package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/metrics"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/store"
	"traffic-studio/internal/xact"
)

// HTTPDeps are the extra dependencies of the HTTP handler.
type HTTPDeps struct {
	Auth    *xact.Authorizer
	WS      http.Handler
	Metrics *metrics.Registry
	DevDir  string // project root holding dev/ and plugins/ (development mode)
}

// Handler returns the HTTP handler: REST under /traffic/api/v1, the live
// WebSocket at /traffic/ws, health endpoints, and in development mode the
// request bridge and harness under /traffic/dev.
func (s *Service) Handler(d HTTPDeps) http.Handler {
	mux := http.NewServeMux()
	p := config.PathPrefix
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.Version})
	})
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		ready, checks := true, map[string]string{}
		if s.Ready != nil {
			ready, checks = s.Ready()
		}
		code := http.StatusOK
		if !ready {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, map[string]any{"ready": ready, "checks": checks})
	})
	if d.Metrics != nil {
		mux.Handle("GET /metrics", d.Metrics)
	}
	if d.WS != nil {
		mux.Handle("GET "+p+"/ws", d.WS)
	}
	mux.HandleFunc("POST "+p+"/api/v1/uploads", s.auth(d, PermEngineer, s.upload))
	mux.HandleFunc("POST "+p+"/api/v1/ops/{op}", s.auth(d, PermView, s.restOp))
	mux.HandleFunc("GET "+p+"/api/v1/networks/{id}/geometry", s.auth(d, PermView, s.geometry))
	mux.HandleFunc("GET "+p+"/api/v1/networks/{id}/signals.csv", s.auth(d, PermView, s.versionFile("traffic-signals.csv", "text/csv")))
	mux.HandleFunc("GET "+p+"/api/v1/networks/{id}/signals.geojson", s.auth(d, PermView, s.versionFile("traffic-signals.geojson", "application/geo+json")))
	mux.HandleFunc("GET "+p+"/api/v1/runs/{id}/manifest", s.auth(d, PermView, s.runManifest))
	mux.HandleFunc("GET "+p+"/api/v1/runs/{id}/log", s.auth(d, PermEngineer, s.runLog))
	mux.HandleFunc("GET "+p+"/api/v1/runs/{id}/export/{kind}", s.auth(d, PermView, s.exportCSV))
	mux.HandleFunc("GET "+p+"/api/v1/scenarios/{id}/od.csv", s.auth(d, PermView, s.exportOD))
	mux.HandleFunc("GET "+p+"/api/v1/runs/{id}/report.pdf", s.auth(d, PermView, s.runReport))
	mux.HandleFunc("GET "+p+"/api/v1/comparisons/report.pdf", s.auth(d, PermView, s.comparisonReport))
	mux.HandleFunc("POST "+p+"/api/v1/packages", s.auth(d, PermAdmin, s.uploadPackage))
	mux.HandleFunc("GET "+p+"/api/v1/packages/{id}", s.auth(d, PermAdmin, s.downloadPackage))
	if s.Cfg.DevMode {
		mux.HandleFunc("POST "+p+"/dev/request/{op}", s.devRequest)
		mux.HandleFunc("GET "+p+"/dev/", s.devStatic(d.DevDir))
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, p+"/dev/", http.StatusFound) })
	}
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": map[string]string{"message": msg}})
}

type authedHandler func(w http.ResponseWriter, r *http.Request, c Caller)

// auth validates the forwarded XACT bearer token and the permission.
func (s *Service) auth(d HTTPDeps, perm string, h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
			httpError(w, http.StatusUnauthorized, "Sign in to XACT first.")
			return
		}
		var c Caller
		if s.Cfg.DevMode && parts[1] == "dev" {
			c = devCaller(s.Cfg)
		} else {
			sess, err := d.Auth.Session(r.Context(), parts[1])
			if err != nil {
				code := http.StatusUnauthorized
				if !errors.Is(err, xact.ErrUnauthorized) {
					code = http.StatusServiceUnavailable
				}
				httpError(w, code, err.Error())
				return
			}
			if sess.Tenant != s.Cfg.Tenant {
				httpError(w, http.StatusForbidden, "This service serves another organisation.")
				return
			}
			c = Caller{UserID: sess.UserID, Tenant: sess.Tenant, Scope: s.Cfg.Scope, Permissions: sess.Permissions, Token: parts[1]}
		}
		if !c.Can(perm) {
			httpError(w, http.StatusForbidden, "This needs the "+perm+" permission for Traffic Studio.")
			return
		}
		h(w, r, c)
	}
}

func devCaller(cfg config.Config) Caller {
	return Caller{UserID: "dev", Tenant: cfg.Tenant, Scope: cfg.Scope, Permissions: map[string]bool{PermAdmin: true}, Token: "dev"}
}

// upload stores an OSM file (IMP-03). Gzip input is decompressed with the
// same size limit, which also protects against decompression bombs.
func (s *Service) upload(w http.ResponseWriter, r *http.Request, c Caller) {
	name := filepath.Base(r.URL.Query().Get("filename"))
	lower := strings.ToLower(name)
	gz := strings.HasSuffix(lower, ".gz")
	base := strings.TrimSuffix(lower, ".gz")
	if !strings.HasSuffix(base, ".osm") && !strings.HasSuffix(base, ".osm.xml") && !strings.HasSuffix(base, ".xml") {
		httpError(w, http.StatusBadRequest, "Upload an .osm or .osm.xml file (optionally .gz).")
		return
	}
	limit := s.Cfg.MaxUploadBytes
	r.Body = http.MaxBytesReader(w, r.Body, limit+1)
	dir := s.Layout.Uploads(c.Tenant, c.Scope)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		httpError(w, http.StatusInternalServerError, "Storage unavailable.")
		return
	}
	id := ids.New()
	path := filepath.Join(dir, id+".osm.xml")
	f, err := os.Create(path)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "Storage unavailable.")
		return
	}
	var src io.Reader = r.Body
	if gz {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			f.Close()
			os.Remove(path)
			httpError(w, http.StatusBadRequest, "The file is not valid gzip.")
			return
		}
		defer zr.Close()
		src = zr
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, limit+1))
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err != nil || n > limit {
		os.Remove(path)
		var mbe *http.MaxBytesError
		if n > limit || errors.As(err, &mbe) {
			httpError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("The file is larger than %d MB.", limit>>20))
			return
		}
		httpError(w, http.StatusBadRequest, "Upload failed.")
		return
	}
	info, err := osm.Inspect(path)
	if err != nil {
		os.Remove(path)
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	u := &store.Upload{ID: id, Tenant: c.Tenant, Scope: c.Scope, Filename: name, Path: path, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), CreatedBy: c.UserID}
	if err := s.Store.SaveUpload(r.Context(), u); err != nil {
		os.Remove(path)
		httpError(w, http.StatusInternalServerError, "Could not record the upload.")
		return
	}
	s.audit(r.Context(), c, "upload_osm", id, "ok", fmt.Sprintf("%s, %d bytes", name, n))
	writeJSON(w, http.StatusOK, map[string]any{"upload_id": id, "bytes": n, "nodes": info.Nodes,
		"bounds": []float64{info.BBox.West, info.BBox.South, info.BBox.East, info.BBox.North}})
}

func (s *Service) versionDir(r *http.Request, c Caller) (string, string, error) {
	id := r.PathValue("id")
	if !ids.Valid(id) {
		return "", "", store.ErrNotFound
	}
	n, err := s.Store.GetNetwork(r.Context(), c.Tenant, c.Scope, id)
	if err != nil {
		return "", "", err
	}
	num := n.ActiveVersion
	if v := r.URL.Query().Get("version"); v != "" {
		if num, err = strconv.Atoi(v); err != nil || num < 1 {
			return "", "", store.ErrNotFound
		}
	}
	if num == 0 {
		return "", "", store.ErrNotFound
	}
	ver, err := s.Store.GetVersion(r.Context(), n.ID, num)
	if err != nil {
		return "", "", err
	}
	return s.Layout.Version(c.Tenant, c.Scope, n.ID, num), ver.Files[fmt.Sprintf("versions/%d/geometry.json.gz", num)], nil
}

// geometry serves the pre-compressed WGS84 geometry with an ETag (IMP-11).
func (s *Service) geometry(w http.ResponseWriter, r *http.Request, c Caller) {
	dir, hash, err := s.versionDir(r, c)
	if err != nil {
		httpError(w, http.StatusNotFound, "Network or version not found.")
		return
	}
	etag := `"` + hash + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if hash != "" && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := os.Open(filepath.Join(dir, "geometry.json.gz"))
	if err != nil {
		httpError(w, http.StatusNotFound, "Geometry not available.")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		io.Copy(w, f)
		return
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "Geometry unreadable.")
		return
	}
	io.Copy(w, zr)
}

func (s *Service) versionFile(name, contentType string) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, c Caller) {
		dir, _, err := s.versionDir(r, c)
		if err != nil {
			httpError(w, http.StatusNotFound, "Network or version not found.")
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeFile(w, r, filepath.Join(dir, name))
	}
}

func (s *Service) runDirFor(r *http.Request, c Caller) (string, error) {
	id := r.PathValue("id")
	if !ids.Valid(id) {
		return "", store.ErrNotFound
	}
	run, err := s.Store.GetRun(r.Context(), c.Tenant, c.Scope, id)
	if err != nil {
		return "", err
	}
	return s.Layout.Run(c.Tenant, c.Scope, run.NetworkID, run.ID), nil
}

func (s *Service) runManifest(w http.ResponseWriter, r *http.Request, c Caller) {
	dir, err := s.runDirFor(r, c)
	if err != nil {
		httpError(w, http.StatusNotFound, "Run not found.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="run-`+r.PathValue("id")+`.json"`)
	http.ServeFile(w, r, filepath.Join(dir, "run.json"))
}

func (s *Service) runLog(w http.ResponseWriter, r *http.Request, c Caller) {
	dir, err := s.runDirFor(r, c)
	if err != nil {
		httpError(w, http.StatusNotFound, "Run not found.")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, tailFile(filepath.Join(dir, "sumo.log"), 64<<10))
}

func tailFile(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, _ := f.Stat()
	if off := st.Size() - n; off > 0 {
		f.Seek(off, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}

// devRequest is the development-only bridge that stands in for XACT's NATS
// request path. It is registered only when TRAFFIC_DEV_MODE passes the
// configuration guards (development environment, loopback listener).
func (s *Service) devRequest(w http.ResponseWriter, r *http.Request) {
	var env struct {
		RequestID string          `json:"request_id"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&env); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]string{"code": "invalid", "message": "Invalid request"}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	data, err := s.Call(ctx, devCaller(s.Cfg), r.PathValue("op"), env.RequestID, env.Payload)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "request_id": env.RequestID, "error": toRPC(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "request_id": env.RequestID, "data": data})
}

// devStatic serves the harness page, the widget script and optionally a
// local Leaflet build.
func (s *Service) devStatic(root string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, config.PathPrefix+"/dev/")
		var path string
		switch {
		case rel == "" || rel == "index.html":
			path = filepath.Join(root, "dev", "harness.html")
		case rel == "traffic-studio.js":
			path = filepath.Join(root, "plugins", "widgets", "traffic-studio", "traffic-studio.js")
		case rel == "traffic-dashboards.js":
			path = filepath.Join(root, "plugins", "widgets", "traffic-studio", "traffic-dashboards.js")
		case rel == "traffic-live.js":
			path = filepath.Join(root, "plugins", "map-layer", "traffic-live.js")
		case strings.HasPrefix(rel, "leaflet/") && s.Cfg.DevLeafletDir != "":
			name := filepath.Base(rel)
			if name != "leaflet.js" && name != "leaflet.css" && !strings.HasSuffix(name, ".png") {
				http.NotFound(w, r)
				return
			}
			sub := ""
			if strings.HasPrefix(rel, "leaflet/images/") {
				sub = "images"
			}
			path = filepath.Join(s.Cfg.DevLeafletDir, sub, name)
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, path)
	}
}

func removeAll(dir string) error {
	if dir == "" || dir == "/" {
		return errors.New("refusing to remove root")
	}
	return os.RemoveAll(dir)
}

// restOp runs any operation over REST for scripts and the Python SDK
// (API-01, API-03): POST /api/v1/ops/{op} with the payload as the body and
// an optional Idempotency-Key header for write retries (API-04).
func (s *Service) restOp(w http.ResponseWriter, r *http.Request, c Caller) {
	op := r.PathValue("op")
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		httpError(w, http.StatusRequestEntityTooLarge, "The request body is too large.")
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	res, err := s.Call(r.Context(), c, op, r.Header.Get("Idempotency-Key"), raw)
	if err != nil {
		e := toRPC(err)
		code := map[string]int{"invalid": http.StatusBadRequest, "forbidden": http.StatusForbidden, "not_found": http.StatusNotFound,
			"conflict": http.StatusConflict, "unavailable": http.StatusServiceUnavailable, "quota": http.StatusInsufficientStorage}[e.Code]
		if code == 0 {
			code = http.StatusInternalServerError
		}
		writeJSON(w, code, map[string]any{"ok": false, "error": map[string]string{"code": e.Code, "message": e.Message}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": res})
}

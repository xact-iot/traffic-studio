package api

import (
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
	"strings"
	"time"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/promote"
)

// ---- Promotion packages (SCN-07, PRM-01..09) ----

func (s *Service) promoter() *promote.Promoter {
	return &promote.Promoter{Store: s.Store, Layout: s.Layout, Installation: s.Cfg.Installation, ServiceVersion: s.Version, SUMOVersion: s.Tools.Version()}
}

func (s *Service) packageDir(c Caller) string {
	return filepath.Join(s.Layout.Tenant(c.Tenant, c.Scope), "packages")
}

// promotionView hides the package path.
func promotionView(p *model.Promotion) *model.Promotion {
	v := *p
	v.File = ""
	return &v
}

func (s *Service) exportPackage(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var sel promote.Selection
	if err := decode(raw, &sel); err != nil {
		return nil, err
	}
	if len(sel.NetworkIDs)+len(sel.ScenarioIDs)+len(sel.TemplateIDs)+len(sel.AdapterIDs) == 0 && !sel.AllTemplates {
		return nil, errf("invalid", "Choose what to export.")
	}
	for _, list := range [][]string{sel.NetworkIDs, sel.ScenarioIDs, sel.TemplateIDs, sel.AdapterIDs} {
		for _, id := range list {
			if !ids.Valid(id) && !strings.HasPrefix(id, "builtin-") {
				return nil, errf("invalid", "Invalid id %q.", id)
			}
		}
	}
	dir := s.packageDir(c)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	rec := &model.Promotion{ID: ids.New(), Tenant: c.Tenant, Scope: c.Scope, Direction: "export", State: "exporting", Installation: s.Cfg.Installation, CreatedBy: c.UserID}
	rec.File = filepath.Join(dir, rec.ID+".tspkg")
	rec.Filename = fmt.Sprintf("traffic-studio-%s-%s.tspkg", strings.ReplaceAll(s.Cfg.Installation, " ", "-"), time.Now().UTC().Format("20060102-1504"))
	if err := s.Store.SavePromotion(ctx, rec); err != nil {
		return nil, err
	}
	job, err := s.startJob(ctx, c, "", "export_package", [][2]string{{"export", "Export objects and dependencies"}}, 30*time.Minute,
		func(bg context.Context, job *model.Job, step jobStep) (string, error) {
			step("export", "running", "")
			m, err := s.promoter().Export(bg, c.Tenant, c.Scope, c.UserID, sel, rec.File)
			if err != nil {
				rec.State, rec.Error = "failed", err.Error()
				s.Store.SavePromotion(bg, rec)
				return "", err
			}
			info, _ := os.Stat(rec.File)
			rec.State, rec.Checksum = "exported", m.Checksum
			rec.Manifest, _ = json.Marshal(m)
			if info != nil {
				rec.Bytes = info.Size()
			}
			if err := s.Store.SavePromotion(bg, rec); err != nil {
				return "", err
			}
			job.Result = map[string]any{"promotion_id": rec.ID, "checksum": m.Checksum, "objects": len(m.Objects), "bytes": rec.Bytes}
			step("export", "done", fmt.Sprintf("%d objects, %.1f MB", len(m.Objects), float64(rec.Bytes)/1e6))
			return "", nil
		}, func(bg context.Context, job *model.Job, err error) {
			if err != nil {
				s.audit(bg, c, "export_package", rec.ID, "failed", err.Error())
				return
			}
			s.audit(bg, c, "export_package", rec.ID, "ok", "checksum "+rec.Checksum)
		})
	if err != nil {
		return nil, err
	}
	return map[string]any{"job": job, "promotion": promotionView(rec)}, nil
}

func (s *Service) listPromotions(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	list, err := s.Store.ListPromotions(ctx, c.Tenant, c.Scope)
	if err != nil {
		return nil, err
	}
	out := make([]*model.Promotion, len(list))
	for i := range list {
		out[i] = promotionView(&list[i])
	}
	return map[string]any{"promotions": out}, nil
}

// importedPackage loads an uploaded package's record and extracted files.
func (s *Service) importedPackage(ctx context.Context, c Caller, id string) (*model.Promotion, string, *promote.Manifest, error) {
	rec, err := s.Store.GetPromotion(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, "", nil, err
	}
	if rec.Direction != "import" {
		return nil, "", nil, errf("invalid", "This is an exported package; import it on the target installation.")
	}
	dir := rec.File + ".d"
	var m promote.Manifest
	if err := json.Unmarshal(rec.Manifest, &m); err != nil {
		return nil, "", nil, err
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, "", nil, errf("unavailable", "The package files are gone; upload the package again.")
	}
	return rec, dir, &m, nil
}

func (s *Service) promotionDryRun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	rec, dir, m, err := s.importedPackage(ctx, c, id)
	if err != nil {
		return nil, err
	}
	rep, err := s.promoter().DryRun(ctx, c.Tenant, c.Scope, dir, m)
	if err != nil {
		return nil, errf("invalid", "%v", err)
	}
	rec.Report, _ = json.Marshal(rep)
	s.Store.SavePromotion(ctx, rec)
	s.audit(ctx, c, "promotion_dry_run", rec.ID, "ok", fmt.Sprintf("checksum %s; %d new, %d changed, %d unchanged, %d conflicts", rec.Checksum, rep.Counts["new"], rep.Counts["changed"], rep.Counts["unchanged"], rep.Counts["conflict"]))
	return rep, nil
}

func (s *Service) applyPromotion(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		Overwrite bool   `json:"overwrite_conflicts"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	rec, dir, m, err := s.importedPackage(ctx, c, p.ID)
	if err != nil {
		return nil, err
	}
	if rec.State == "applied" {
		return nil, errf("invalid", "This package is already applied.")
	}
	job, err := s.startJob(ctx, c, "", "apply_promotion", [][2]string{{"apply", "Apply the package"}}, 30*time.Minute,
		func(bg context.Context, job *model.Job, step jobStep) (string, error) {
			step("apply", "running", "")
			rep, err := s.promoter().Apply(bg, rec, dir, m, c.UserID, p.Overwrite)
			if err != nil {
				if errors.Is(err, promote.ErrConflicts) {
					err = errors.New("the package has conflicts; review the dry run and choose to overwrite them")
				}
				fresh, _ := s.Store.GetPromotion(bg, c.Tenant, c.Scope, rec.ID)
				if fresh != nil && fresh.State != "applied" {
					fresh.Error = err.Error()
					s.Store.SavePromotion(bg, fresh)
				}
				return "", err
			}
			job.Result = rep
			step("apply", "done", fmt.Sprintf("%d new, %d changed, %d unchanged", rep.Counts["new"], rep.Counts["changed"], rep.Counts["unchanged"]))
			return "", nil
		}, func(bg context.Context, job *model.Job, err error) {
			outcome, detail := "ok", "checksum "+rec.Checksum
			if err != nil {
				outcome, detail = "failed", detail+"; "+err.Error()
			}
			s.audit(bg, c, "apply_promotion", rec.ID, outcome, detail)
		})
	if err != nil {
		return nil, err
	}
	return map[string]any{"job": job}, nil
}

func (s *Service) rollbackPromotion(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	rec, err := s.Store.GetPromotion(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	if err := s.promoter().Rollback(ctx, rec, c.UserID); err != nil {
		s.audit(ctx, c, "rollback_promotion", rec.ID, "failed", "checksum "+rec.Checksum+"; "+err.Error())
		return nil, errf("invalid", "%v", err)
	}
	s.audit(ctx, c, "rollback_promotion", rec.ID, "ok", "checksum "+rec.Checksum)
	return promotionView(rec), nil
}

// uploadPackage receives a promotion package, verifies it and records it
// for a dry run (PRM-04).
func (s *Service) uploadPackage(w http.ResponseWriter, r *http.Request, c Caller) {
	dir := s.packageDir(c)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		httpError(w, http.StatusInternalServerError, "Storage unavailable.")
		return
	}
	limit := s.Cfg.MaxUploadBytes * 4
	r.Body = http.MaxBytesReader(w, r.Body, limit+1)
	rec := &model.Promotion{ID: ids.New(), Tenant: c.Tenant, Scope: c.Scope, Direction: "import", State: "uploaded", CreatedBy: c.UserID,
		Filename: filepath.Base(r.URL.Query().Get("filename"))}
	rec.File = filepath.Join(dir, rec.ID+".tspkg")
	f, err := os.Create(rec.File)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "Storage unavailable.")
		return
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, limit+1))
	f.Close()
	if err != nil || n > limit {
		os.Remove(rec.File)
		httpError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Upload failed or the package is larger than %d MB.", limit>>20))
		return
	}
	m, err := promote.Extract(rec.File, rec.File+".d", limit*4)
	if err != nil {
		os.RemoveAll(rec.File + ".d")
		os.Remove(rec.File)
		s.audit(r.Context(), c, "upload_package", rec.ID, "failed", err.Error())
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec.Checksum, rec.Installation, rec.Bytes = m.Checksum, m.Installation, n
	rec.Manifest, _ = json.Marshal(m)
	if err := s.Store.SavePromotion(r.Context(), rec); err != nil {
		httpError(w, http.StatusInternalServerError, "Storage unavailable.")
		return
	}
	s.audit(r.Context(), c, "upload_package", rec.ID, "ok", fmt.Sprintf("checksum %s from %s (file sha256 %s)", m.Checksum, m.Installation, hex.EncodeToString(h.Sum(nil))[:16]))
	writeJSON(w, http.StatusOK, promotionView(rec))
}

// downloadPackage serves an exported package.
func (s *Service) downloadPackage(w http.ResponseWriter, r *http.Request, c Caller) {
	rec, err := s.Store.GetPromotion(r.Context(), c.Tenant, c.Scope, r.PathValue("id"))
	if err != nil || rec.Direction != "export" || rec.State != "exported" {
		httpError(w, http.StatusNotFound, "No such package.")
		return
	}
	f, err := os.Open(rec.File)
	if err != nil {
		httpError(w, http.StatusNotFound, "The package file is gone; export again.")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, rec.Filename))
	w.Header().Set("Cache-Control", "no-store")
	s.audit(r.Context(), c, "download_package", rec.ID, "ok", "checksum "+rec.Checksum)
	io.Copy(w, f)
}

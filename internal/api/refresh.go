package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
)

// refreshNetwork rebuilds the draft from a new OSM snapshot and re-applies
// its edits, reporting conflicts (NET-07).
func (s *Service) refreshNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		NetworkID string `json:"network_id"`
		Source    string `json:"source"` // overpass (default) or upload
		UploadID  string `json:"upload_id"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID)
	if err != nil {
		return nil, err
	}
	if n.Status != "ready" {
		return nil, errf("invalid", "The network is not ready.")
	}
	var uploadPath, uploadName string
	switch p.Source {
	case "", "overpass":
		p.Source = "overpass"
		if len(s.Cfg.OverpassURLs) == 0 {
			return nil, errf("invalid", "No Overpass endpoint is configured; upload an OSM file instead.")
		}
	case "upload":
		if !ids.Valid(p.UploadID) {
			return nil, errf("invalid", "Upload the OSM file first.")
		}
		u, err := s.Store.GetUpload(ctx, c.Tenant, c.Scope, p.UploadID)
		if err != nil {
			return nil, errf("invalid", "The uploaded file was not found; upload it again.")
		}
		uploadPath, uploadName = u.Path, u.Filename
	default:
		return nil, errf("invalid", "Source must be overpass or upload.")
	}
	steps := [][2]string{{"download", "Get the OpenStreetMap snapshot"}, {"rebase", "Convert and check edits"},
		{"convert", "Re-apply road edits"}, {"model", "Rebuild intersections"}, {"validate", "Validate"}}
	job, err := s.startJob(ctx, c, n.ID, "refresh", steps, 30*time.Minute, func(bg context.Context, job *model.Job, step jobStep) (string, error) {
		step("download", "running", "")
		tmp := filepath.Join(s.Layout.Source(n.Tenant, n.Scope, n.ID), "refresh-download.osm.xml")
		defer os.Remove(tmp)
		var prov osm.Provenance
		if uploadPath != "" {
			if err := osm.Validate(uploadPath); err != nil {
				return "", fmt.Errorf("uploaded file: %w", err)
			}
			sum, size, err := osm.Hash(uploadPath)
			if err != nil {
				return "", err
			}
			prov = osm.Provenance{Source: "upload", Filename: uploadName, RetrievedAt: time.Now().UTC(), SHA256: sum, Bytes: size, Licence: osm.Licence, Attribution: osm.Attribution}
			tmp = uploadPath
		} else {
			var err error
			if prov, err = s.Importer.Downloader.Download(bg, n.Area.BBox(), tmp); err != nil {
				return "", err
			}
		}
		step("download", "done", fmt.Sprintf("%.1f MB", float64(prov.Bytes)/1e6))
		res, logTail, err := s.Editor.Refresh(bg, n, tmp, prov, func(name, state, detail string) { step(name, state, detail) })
		if err != nil {
			return logTail, err
		}
		job.Result = res
		return "", nil
	}, func(bg context.Context, job *model.Job, err error) {
		if err != nil {
			s.audit(bg, c, "refresh_network", n.ID, "failed", job.Error)
			return
		}
		res := job.Result.(*editor.RefreshResult)
		s.audit(bg, c, "refresh_network", n.ID, "ok", fmt.Sprintf("draft version %d, %d edits re-applied, %d conflicts", res.Version.Number, res.Reapplied, len(res.Conflicts)))
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "refresh_network", n.ID, "started", p.Source)
	return job, nil
}

// Package api implements the application operations (spec Appendix A) and
// the REST endpoints. NATS requests, REST calls and the development bridge
// share one router, so every path enforces the same permissions (ROLE-01).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"
	"traffic-studio/internal/control"
	"traffic-studio/internal/editor"

	"traffic-studio/internal/config"
	"traffic-studio/internal/files"
	"traffic-studio/internal/geo"
	"traffic-studio/internal/ids"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/session"
	"traffic-studio/internal/store"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/sumotools"
	"traffic-studio/internal/xact"
)

// Permissions from the manifest, in increasing order.
const (
	PermView     = "view"
	PermOperate  = "operate"
	PermEngineer = "engineer"
	PermAdmin    = "admin"
)

var permRank = map[string]int{PermView: 1, PermOperate: 2, PermEngineer: 3, PermAdmin: 4}

// Caller is an authenticated user.
type Caller struct {
	UserID      string
	Tenant      string
	Scope       string
	Permissions map[string]bool
	Token       string
}

// Can reports whether the caller holds perm or a higher permission.
func (c Caller) Can(perm string) bool {
	need := permRank[perm]
	for p, ok := range c.Permissions {
		if ok && permRank[p] >= need {
			return true
		}
	}
	return false
}

// Effective returns the caller's permissions including implied lower ones.
func (c Caller) Effective() map[string]bool {
	out := map[string]bool{}
	for p := range permRank {
		out[p] = c.Can(p)
	}
	return out
}

// Error is an API error with a stable code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

type opFunc func(ctx context.Context, c Caller, payload json.RawMessage) (any, error)

type operation struct {
	perm  string
	write bool
	fn    opFunc
}

// Service holds dependencies and the operation table.
type Service struct {
	Cfg       config.Config
	Store     *store.Store
	Layout    files.Layout
	Tools     *sumotools.Tools
	Importer  *importer.Importer
	Sessions  *session.Manager
	Tickets   *stream.Tickets
	Publisher *xact.Publisher   // may be nil (development)
	Adapters  *control.Registry // may be nil (development without NATS)
	Editor    *editor.Editor
	Log       *slog.Logger
	Version   string
	Ready     func() (bool, map[string]string)

	ops map[string]operation
}

// New builds the service and its operation table.
func New(s *Service) *Service {
	if s.Editor == nil {
		s.Editor = &editor.Editor{Store: s.Store, Layout: s.Layout, Tools: s.Tools, Log: s.Log}
	}
	s.ops = map[string]operation{
		"get_status":               {PermView, false, s.getStatus},
		"list_profiles":            {PermView, false, s.listProfiles},
		"list_networks":            {PermView, false, s.listNetworks},
		"get_network":              {PermView, false, s.getNetwork},
		"import_network":           {PermEngineer, true, s.importNetwork},
		"cancel_import":            {PermEngineer, true, s.cancelImport},
		"get_job":                  {PermView, false, s.getJob},
		"update_network":           {PermEngineer, true, s.updateNetwork},
		"delete_network":           {PermAdmin, true, s.deleteNetwork},
		"list_intersections":       {PermView, false, s.listIntersections},
		"get_intersection":         {PermView, false, s.getIntersection},
		"list_scenarios":           {PermView, false, s.listScenarios},
		"get_scenario":             {PermView, false, s.getScenario},
		"update_scenario":          {PermEngineer, true, s.updateScenario},
		"start_session":            {PermOperate, true, s.startSession},
		"control_session":          {PermOperate, true, s.controlSession},
		"open_stream":              {PermView, false, s.openStream},
		"list_runs":                {PermView, false, s.listRuns},
		"get_run":                  {PermView, false, s.getRun},
		"delete_run":               {PermEngineer, true, s.deleteRun},
		"get_audit":                {PermAdmin, false, s.getAudit},
		"list_adapters":            {PermView, false, s.listAdapters},
		"create_adapter":           {PermAdmin, true, s.createAdapter},
		"update_adapter":           {PermAdmin, true, s.updateAdapter},
		"rotate_adapter_key":       {PermAdmin, true, s.rotateAdapterKey},
		"delete_adapter":           {PermAdmin, true, s.deleteAdapter},
		"signal_command":           {PermOperate, true, s.signalCommand},
		"create_scenario":          {PermEngineer, true, s.createScenario},
		"delete_scenario":          {PermEngineer, true, s.deleteScenario},
		"start_batch":              {PermOperate, true, s.startBatch},
		"list_batches":             {PermView, false, s.listBatches},
		"get_batch":                {PermView, false, s.getBatch},
		"cancel_batch":             {PermOperate, true, s.cancelBatch},
		"delete_batch":             {PermEngineer, true, s.deleteBatch},
		"incident":                 {PermOperate, true, s.incidentCommand},
		"save_run_incidents":       {PermEngineer, true, s.saveRunIncidents},
		"rerun":                    {PermOperate, true, s.rerun},
		"get_results":              {PermView, false, s.getResults},
		"compare_runs":             {PermView, false, s.compareRuns},
		"save_comparison":          {PermOperate, true, s.saveComparison},
		"list_comparisons":         {PermView, false, s.listComparisons},
		"delete_comparison":        {PermOperate, true, s.deleteComparison},
		"pin_run":                  {PermOperate, true, s.pinRun},
		"purge_run_outputs":        {PermEngineer, true, s.purgeRunOutputs},
		"get_storage":              {PermView, false, s.getStorage},
		"list_versions":            {PermView, false, s.listVersions},
		"edit_intersection":        {PermEngineer, true, s.editIntersection},
		"edit_intersections":       {PermEngineer, true, s.editIntersections},
		"review_network":           {PermView, false, s.reviewNetwork},
		"intersection_details":     {PermView, false, s.intersectionDetails},
		"patch_network":            {PermEngineer, true, s.patchNetwork},
		"publish_version":          {PermEngineer, true, s.publishVersion},
		"discard_draft":            {PermEngineer, true, s.discardDraft},
		"get_edge":                 {PermView, false, s.getEdge},
		"create_corridor":          {PermEngineer, true, s.createCorridor},
		"delete_corridor":          {PermEngineer, true, s.deleteCorridor},
		"regenerate_demand":        {PermEngineer, true, s.regenerateDemand},
		"green_wave":               {PermView, false, s.greenWave},
		"apply_offsets":            {PermEngineer, true, s.applyOffsets},
		"start_optimizer":          {PermOperate, true, s.startOptimizer},
		"optimizer_results":        {PermView, false, s.optimizerResults},
		"apply_optimizer":          {PermEngineer, true, s.applyOptimizer},
		"save_state":               {PermOperate, true, s.saveState},
		"get_od":                   {PermView, false, s.getOD},
		"update_od":                {PermEngineer, true, s.updateOD},
		"import_counts":            {PermEngineer, true, s.importCounts},
		"calibrate_demand":         {PermEngineer, true, s.calibrateDemand},
		"calibration_report":       {PermView, false, s.calibrationReport},
		"fork_run":                 {PermOperate, true, s.forkRun},
		"refresh_network":          {PermEngineer, true, s.refreshNetwork},
		"copy_intersection":        {PermEngineer, true, s.copyIntersection},
		"list_incident_templates":  {PermView, false, s.listIncidentTemplates},
		"save_incident_template":   {PermEngineer, true, s.saveIncidentTemplate},
		"delete_incident_template": {PermEngineer, true, s.deleteIncidentTemplate},
		"apply_incident_template":  {PermEngineer, true, s.applyIncidentTemplate},
		"dashboard":                {PermView, false, s.dashboard},
		"export_package":           {PermAdmin, true, s.exportPackage},
		"list_promotions":          {PermAdmin, false, s.listPromotions},
		"promotion_dry_run":        {PermAdmin, false, s.promotionDryRun},
		"apply_promotion":          {PermAdmin, true, s.applyPromotion},
		"rollback_promotion":       {PermAdmin, true, s.rollbackPromotion},
	}
	return s
}

// Operations lists operation names, for the manifest and the NATS listener.
func (s *Service) Operations() []string {
	out := make([]string, 0, len(s.ops))
	for k := range s.ops {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Call runs an operation for an authenticated caller. requestID enables
// idempotent retries of write operations (API-04).
func (s *Service) Call(ctx context.Context, c Caller, op, requestID string, payload json.RawMessage) (any, error) {
	o, ok := s.ops[op]
	if !ok {
		return nil, errf("invalid", "unknown operation %q", op)
	}
	if !c.Can(o.perm) {
		s.Log.Info("permission denied", "op", op, "user", c.UserID, "needs", o.perm)
		return nil, errf("forbidden", "This needs the %s permission for Traffic Studio.", o.perm)
	}
	if len(payload) == 0 || string(payload) == "null" {
		payload = json.RawMessage("{}")
	}
	if !o.write || requestID == "" {
		return o.fn(ctx, c, payload)
	}
	hash := ids.Hash(op + "\x00" + string(payload))
	actor := c.Tenant + "/" + c.UserID
	if saved, found, err := s.Store.MutationResult(ctx, actor, requestID, hash); err != nil {
		return nil, errf("invalid", "%v", err)
	} else if found {
		var v any
		json.Unmarshal([]byte(saved), &v)
		return v, nil
	}
	res, err := o.fn(ctx, c, payload)
	if err != nil {
		return nil, err
	}
	if raw, merr := json.Marshal(res); merr == nil {
		s.Store.SaveMutationResult(ctx, actor, requestID, hash, string(raw))
	}
	return res, nil
}

// HandleNATS adapts the service to the XACT listener.
func (s *Service) HandleNATS(ctx context.Context, sess xact.Session, op string, req xact.Request) xact.Response {
	c := Caller{UserID: sess.UserID, Tenant: sess.Tenant, Scope: s.Cfg.Scope, Permissions: sess.Permissions, Token: req.Session}
	res := xact.Response{ID: req.ID}
	data, err := s.Call(ctx, c, op, req.ID, req.Payload)
	if err != nil {
		res.Error = toRPC(err)
		return res
	}
	res.OK, res.Data = true, data
	return res
}

func toRPC(err error) *xact.RPCError {
	var e *Error
	switch {
	case errors.As(err, &e):
		return &xact.RPCError{Code: e.Code, Message: e.Message}
	case errors.Is(err, store.ErrNotFound):
		return &xact.RPCError{Code: "not_found", Message: "Not found."}
	case errors.Is(err, store.ErrConflict):
		return &xact.RPCError{Code: "conflict", Message: "Someone else changed this; reload and try again."}
	case errors.Is(err, session.ErrTooMany), errors.Is(err, session.ErrNotActive), errors.Is(err, session.ErrNotReady):
		return &xact.RPCError{Code: "unavailable", Message: err.Error()}
	}
	return &xact.RPCError{Code: "error", Message: err.Error()}
}

// decode parses a payload strictly: unknown fields are errors.
func decode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errf("invalid", "Invalid request: %v", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errf("invalid", "Invalid request: trailing data")
	}
	return nil
}

func (s *Service) audit(ctx context.Context, c Caller, op, object, outcome, detail string) {
	if err := s.Store.Audit(ctx, c.Tenant, c.Scope, c.UserID, op, object, outcome, detail); err != nil {
		s.Log.Warn("audit write failed", "err", err)
	}
}

// ---- Operations ----

func (s *Service) getStatus(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	ready, checks := true, map[string]string{}
	if s.Ready != nil {
		ready, checks = s.Ready()
	}
	return map[string]any{
		"service_version": s.Version, "sumo_version": s.Tools.Version(), "pinned_sumo": config.PinnedSUMOVersion,
		"ready": ready, "checks": checks, "permissions": c.Effective(), "user_id": c.UserID,
		"sessions": s.Sessions.Active(c.Tenant, c.Scope), "max_sessions": s.Cfg.MaxSessions,
		"max_import_km2": s.Cfg.MaxImportKM2, "max_upload_mb": s.Cfg.MaxUploadBytes >> 20,
		"stream_hz": s.Cfg.StreamHz, "default_region": model.DefaultProfileID, "batch_workers": s.Cfg.BatchWorkers,
	}, nil
}

func (s *Service) listProfiles(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	out := make([]model.RegionProfile, 0, len(model.Profiles))
	for _, p := range model.Profiles {
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) listNetworks(ctx context.Context, c Caller, _ json.RawMessage) (any, error) {
	list, err := s.Store.ListNetworks(ctx, c.Tenant, c.Scope)
	if err != nil {
		return nil, err
	}
	return map[string]any{"networks": list}, nil
}

type idPayload struct {
	ID string `json:"id"`
}

func (s *Service) needID(raw json.RawMessage) (string, error) {
	var p idPayload
	if err := decode(raw, &p); err != nil {
		return "", err
	}
	if !ids.Valid(p.ID) {
		return "", errf("invalid", "A valid id is required.")
	}
	return p.ID, nil
}

func (s *Service) getNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	versions, err := s.Store.ListVersions(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	scenarios, err := s.Store.ListScenarios(ctx, c.Tenant, c.Scope, n.ID)
	if err != nil {
		return nil, err
	}
	jobs, err := s.Store.ListJobs(ctx, c.Tenant, c.Scope, n.ID)
	if err != nil {
		return nil, err
	}
	runs, err := s.Store.ListRuns(ctx, c.Tenant, c.Scope, n.ID, 25)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		runs[i].Manifest = nil
	}
	var job *model.Job
	if len(jobs) > 0 {
		job = &jobs[0]
	}
	return map[string]any{"network": n, "versions": versions, "scenarios": scenarios, "job": job, "runs": runs,
		"attribution": "Map data © OpenStreetMap contributors (ODbL)"}, nil
}

type importPayload struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Area        model.Area `json:"area"`
	DrivingSide string     `json:"driving_side"` // auto, left, right
	Region      string     `json:"region"`
	Source      string     `json:"source"` // overpass or upload
	UploadID    string     `json:"upload_id"`
}

func (s *Service) importNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p importPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 120 {
		return nil, errf("invalid", "Give the network a name (up to 120 characters).")
	}
	if len(p.Description) > 2000 {
		return nil, errf("invalid", "The description is too long.")
	}
	if err := p.Area.Normalize(); err != nil {
		return nil, errf("invalid", "Area: %v", err)
	}
	km2 := p.Area.KM2()
	if p.Source == "" {
		p.Source = "overpass"
	}
	var upload *store.Upload
	switch p.Source {
	case "overpass":
		if km2 > s.Cfg.MaxImportKM2 {
			return nil, errf("invalid", "The area is %.1f km²; downloads are limited to %.0f km². Choose a smaller area or upload an OSM file.", km2, s.Cfg.MaxImportKM2)
		}
		if len(s.Cfg.OverpassURLs) == 0 {
			return nil, errf("invalid", "No Overpass endpoint is configured; upload an OSM file instead.")
		}
	case "upload":
		var err error
		if !ids.Valid(p.UploadID) {
			return nil, errf("invalid", "Upload the OSM file first.")
		}
		if upload, err = s.Store.GetUpload(ctx, c.Tenant, c.Scope, p.UploadID); err != nil {
			return nil, errf("invalid", "The uploaded file was not found; upload it again.")
		}
	default:
		return nil, errf("invalid", "Source must be overpass or upload.")
	}
	if km2 < 0.01 {
		return nil, errf("invalid", "The area is too small.")
	}
	if p.Region == "" {
		p.Region = model.DefaultProfileID
	}
	profile, ok := model.Profiles[p.Region]
	if !ok {
		return nil, errf("invalid", "Unknown region profile %q.", p.Region)
	}
	if used := files.Size(s.Layout.Tenant(c.Tenant, c.Scope)); used > s.Cfg.TenantQuotaBytes {
		return nil, errf("quota", "Storage quota reached (%.1f GB used); delete old runs or networks first.", float64(used)/1e9)
	}
	side, country := geo.DrivingSide(p.Area.BBox().Center())
	sideSource := "detected"
	switch p.DrivingSide {
	case "", "auto":
	case "left", "right":
		if p.DrivingSide != side {
			sideSource = "user"
		}
		side = p.DrivingSide
	default:
		return nil, errf("invalid", "Driving side must be auto, left or right.")
	}
	taken, err := s.Store.NetworkNames(ctx, c.Tenant, c.Scope)
	if err != nil {
		return nil, err
	}
	n := &model.Network{
		ID: ids.New(), Tenant: c.Tenant, Scope: c.Scope, Name: p.Name, Description: p.Description,
		Area: p.Area, AreaKM2: km2, DrivingSide: side, DrivingSideSource: sideSource, Country: country,
		Region: profile.ID, TimeZone: profile.TimeZone, Source: p.Source, Status: "importing", CreatedBy: c.UserID,
	}
	n.DeviceName = ids.UniqueDeviceName(ids.DeviceName(p.Name), n.ID, taken)
	if err := s.Store.CreateNetwork(ctx, n); err != nil {
		return nil, err
	}
	src := importer.Source{}
	if upload != nil {
		src = importer.Source{UploadPath: upload.Path, Filename: upload.Filename}
	}
	job, err := s.Importer.Start(ctx, n, src, c.UserID)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, c, "import_network", n.ID, "started", fmt.Sprintf("%s, %.2f km², %s", p.Name, km2, p.Source))
	return map[string]any{"network": n, "job": job}, nil
}

func (s *Service) cancelImport(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	j, err := s.Store.GetJob(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"cancelled": s.Importer.Cancel(j.ID)}, nil
}

func (s *Service) getJob(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	return s.Store.GetJob(ctx, c.Tenant, c.Scope, id)
}

type updateNetworkPayload struct {
	TimeZone    *string `json:"time_zone"`
	Region      *string `json:"region"`
	ID          string  `json:"id"`
	Revision    int64   `json:"revision"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

func (s *Service) updateNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p updateNetworkPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.ID)
	if err != nil {
		return nil, err
	}
	if p.Revision != n.Revision {
		return nil, store.ErrConflict
	}
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" || len(name) > 120 {
			return nil, errf("invalid", "Give the network a name (up to 120 characters).")
		}
		n.Name = name // the RTDB device name stays stable
	}
	if p.Description != nil {
		if len(*p.Description) > 2000 {
			return nil, errf("invalid", "The description is too long.")
		}
		n.Description = *p.Description
	}
	if p.TimeZone != nil {
		if _, err := time.LoadLocation(*p.TimeZone); err != nil {
			return nil, errf("invalid", "Unknown time zone %q.", *p.TimeZone)
		}
		n.TimeZone = *p.TimeZone
	}
	if p.Region != nil {
		if _, ok := model.Profiles[*p.Region]; !ok {
			return nil, errf("invalid", "Unknown region profile %q.", *p.Region)
		}
		n.Region = *p.Region
	}
	if err := s.Store.UpdateNetwork(ctx, n, p.Revision); err != nil {
		return nil, err
	}
	s.audit(ctx, c, "update_network", n.ID, "ok", "")
	return n, nil
}

func (s *Service) deleteNetwork(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	for _, st := range s.Sessions.Active(c.Tenant, c.Scope) {
		if st.NetworkID == n.ID {
			return nil, errf("conflict", "Stop the running simulation on this network first.")
		}
	}
	if jobs, _ := s.Store.ListJobs(ctx, c.Tenant, c.Scope, n.ID); len(jobs) > 0 && (jobs[0].State == "running" || jobs[0].State == "queued") {
		s.Importer.Cancel(jobs[0].ID)
		time.Sleep(200 * time.Millisecond)
	}
	var inters []model.Intersection
	if v, err := s.Store.GetVersion(ctx, n.ID, n.ActiveVersion); err == nil {
		inters, _ = s.Store.ListIntersections(ctx, v.ID)
	}
	if err := s.Store.DeleteNetwork(ctx, c.Tenant, c.Scope, n.ID); err != nil {
		return nil, err
	}
	dir := s.Layout.Network(c.Tenant, c.Scope, n.ID)
	if err := removeAll(dir); err != nil {
		s.Log.Warn("network files not removed", "dir", dir, "err", err)
	}
	if s.Publisher != nil {
		go s.retireDevices(n, inters)
	}
	s.audit(ctx, c, "delete_network", n.ID, "ok", n.Name)
	return map[string]any{"deleted": n.ID}, nil
}

// retireDevices removes a deleted network's RTDB devices.
func (s *Service) retireDevices(n *model.Network, inters []model.Intersection) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base := "TRAFFIC." + n.DeviceName
	s.Publisher.DeleteDevice(ctx, base, "STATUS")
	for _, in := range inters {
		s.Publisher.DeleteDevice(ctx, base+".INTERSECTIONS", in.DeviceName)
		for _, d := range in.Detectors {
			s.Publisher.DeleteDevice(ctx, base+".DETECTORS", d.Name)
		}
	}
}

type versionPayload struct {
	NetworkID string `json:"network_id"`
	Version   int    `json:"version"`
	ID        string `json:"id,omitempty"`
}

func (s *Service) versionFor(ctx context.Context, c Caller, networkID string, number int) (*model.Network, *model.NetworkVersion, error) {
	n, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, networkID)
	if err != nil {
		return nil, nil, err
	}
	if number == 0 {
		number = n.ActiveVersion
	}
	if number == 0 {
		return nil, nil, errf("unavailable", "The network has no version yet.")
	}
	v, err := s.Store.GetVersion(ctx, n.ID, number)
	return n, v, err
}

func (s *Service) listIntersections(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p versionPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	_, v, err := s.versionFor(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	list, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	type summary struct {
		ID           string  `json:"id"`
		TLID         string  `json:"tl_id"`
		Name         string  `json:"name"`
		DeviceName   string  `json:"device_name"`
		ExternalRef  string  `json:"external_ref,omitempty"`
		Lon          float64 `json:"lon"`
		Lat          float64 `json:"lat"`
		Controllable bool    `json:"controllable"`
		Verified     bool    `json:"verified"`
		Stages       int     `json:"stages"`
		Detectors    int     `json:"detectors"`
		Note         string  `json:"note,omitempty"`
	}
	out := make([]summary, 0, len(list))
	for _, in := range list {
		out = append(out, summary{in.ID, in.TLID, in.Name, in.DeviceName, in.ExternalRef, in.Lon, in.Lat, in.Controllable, in.Verified, len(in.Stages), len(in.Detectors), in.ConversionError})
	}
	return map[string]any{"version": v.Number, "intersections": out}, nil
}

func (s *Service) getIntersection(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p versionPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	_, v, err := s.versionFor(ctx, c, p.NetworkID, p.Version)
	if err != nil {
		return nil, err
	}
	list, err := s.Store.ListIntersections(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	for _, in := range list {
		if in.ID == p.ID || in.TLID == p.ID || (in.ExternalRef != "" && in.ExternalRef == p.ID) {
			return in, nil
		}
	}
	return nil, store.ErrNotFound
}

type networkRef struct {
	NetworkID string `json:"network_id"`
}

type startPayload struct {
	ScenarioID string  `json:"scenario_id"`
	Speed      float64 `json:"speed"`
	// For scripts and training (API-03, CTL-16): run without a live view,
	// with another controller and seed than the scenario's.
	Headless bool                   `json:"headless"`
	Control  *model.ControlSettings `json:"control"`
	Seed     *int64                 `json:"seed"`
}

func (s *Service) startSession(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p startPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !ids.Valid(p.ScenarioID) {
		return nil, errf("invalid", "Choose a scenario.")
	}
	if p.Speed < 0 || p.Speed > 100 {
		return nil, errf("invalid", "Speed must be between 0 (as fast as possible) and 100.")
	}
	if err := s.checkControl(ctx, c, p.Control); err != nil {
		return nil, err
	}
	if p.Seed != nil && *p.Seed < 0 {
		return nil, errf("invalid", "The seed must not be negative.")
	}
	run, err := s.Sessions.Start(ctx, c.Tenant, c.Scope, p.ScenarioID, c.UserID, session.StartOptions{Speed: p.Speed, Headless: p.Headless, Control: p.Control, Seed: p.Seed})
	if err != nil {
		if run != nil {
			return nil, errf("failed", "The simulation could not start: %v", err)
		}
		return nil, err
	}
	s.audit(ctx, c, "start_session", run.ID, "ok", run.ScenarioName)
	return run, nil
}

type controlPayload struct {
	RunID  string  `json:"run_id"`
	Action string  `json:"action"`
	Speed  float64 `json:"speed"`
}

func (s *Service) controlSession(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p controlPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !ids.Valid(p.RunID) {
		return nil, errf("invalid", "A valid run_id is required.")
	}
	st, err := s.Sessions.Control(ctx, c.Tenant, c.Scope, p.RunID, p.Action, p.Speed, c.UserID)
	if err != nil {
		return nil, err
	}
	if p.Action == "stop" {
		s.audit(ctx, c, "control_session", p.RunID, "ok", p.Action)
	}
	return st, nil
}

type runRef struct {
	RunID string `json:"run_id"`
}

func (s *Service) openStream(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p runRef
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !ids.Valid(p.RunID) {
		return nil, errf("invalid", "A valid run_id is required.")
	}
	if _, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, p.RunID); err != nil {
		return nil, err
	}
	ticket, ttl := s.Tickets.Issue(stream.Claims{UserID: c.UserID, Tenant: c.Tenant, Scope: c.Scope, RunID: p.RunID, Token: c.Token})
	return map[string]any{"ticket": ticket, "expires_in": int(ttl.Seconds()), "url": s.Cfg.PublicWSURL, "path": "/ws", "protocol": stream.ProtocolVersion}, nil
}

type listRunsPayload struct {
	NetworkID string `json:"network_id"`
	Limit     int    `json:"limit"`
}

func (s *Service) listRuns(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p listRunsPayload
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if _, err := s.Store.GetNetwork(ctx, c.Tenant, c.Scope, p.NetworkID); err != nil {
		return nil, err
	}
	runs, err := s.Store.ListRuns(ctx, c.Tenant, c.Scope, p.NetworkID, p.Limit)
	for i := range runs {
		runs[i].Manifest = nil
	}
	return map[string]any{"runs": runs}, err
}

func (s *Service) getRun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	events, err := s.Store.ListRunEvents(ctx, r.ID, 500)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"run": r, "events": events}
	if st, ok := s.Sessions.Status(c.Tenant, c.Scope, r.ID); ok {
		out["live"] = st
	}
	return out, nil
}

func (s *Service) deleteRun(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	id, err := s.needID(raw)
	if err != nil {
		return nil, err
	}
	r, err := s.Store.GetRun(ctx, c.Tenant, c.Scope, id)
	if err != nil {
		return nil, err
	}
	if model.RunActive(r.State) {
		return nil, errf("conflict", "Stop the run before deleting it.")
	}
	if r.CreatedBy != c.UserID && !c.Can(PermAdmin) {
		return nil, errf("forbidden", "Only the run's creator or an administrator can delete it.")
	}
	if err := s.Store.DeleteRun(ctx, c.Tenant, c.Scope, r.ID); err != nil {
		return nil, err
	}
	if err := s.Sessions.DeleteRunFiles(r); err != nil {
		s.Log.Warn("run files not removed", "run", r.ID, "err", err)
	}
	s.audit(ctx, c, "delete_run", r.ID, "ok", "")
	return map[string]any{"deleted": r.ID}, nil
}

func (s *Service) getAudit(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
	var p struct {
		Limit int `json:"limit"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	list, err := s.Store.ListAudit(ctx, c.Tenant, c.Scope, p.Limit)
	return map[string]any{"entries": list}, err
}

// checkControl validates a run's control override.
func (s *Service) checkControl(ctx context.Context, c Caller, ctl *model.ControlSettings) error {
	if ctl == nil {
		return nil
	}
	names := []string{ctl.Default}
	for _, a := range ctl.Assignments {
		names = append(names, a.Controller)
	}
	for _, name := range names {
		if name == "" || name == control.FixedTime || control.Builtins[name] != nil {
			continue
		}
		if _, native := control.NativePrograms[name]; native {
			continue
		}
		if _, _, err := s.Store.GetAdapter(ctx, c.Tenant, name); err != nil {
			return errf("invalid", "%q is not a built-in strategy or a registered adapter.", name)
		}
	}
	return nil
}

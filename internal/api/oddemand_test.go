package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"traffic-studio/internal/config"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/session"
	"traffic-studio/internal/stream"
	"traffic-studio/internal/testenv"
)

// TestODAndCalibration builds a gravity OD matrix, edits it, generates
// demand from it, runs it, then calibrates to counts that differ from the
// run and checks the GEH statistic improves (DEM-03, 08, 13-15).
func TestODAndCalibration(t *testing.T) {
	e := testenv.Import(t)
	ctx := context.Background()
	sessions := session.NewManager(e.Store, e.Layout, e.Tools, stream.NewHub(), e.Log)
	t.Cleanup(func() { sessions.Shutdown(context.Background()) })
	svc := New(&Service{Cfg: config.Config{Scope: "default"}, Store: e.Store, Layout: e.Layout, Tools: e.Tools, Sessions: sessions, Log: e.Log,
		Importer: importer.New(e.Store, e.Layout, e.Tools, osm.Downloader{}, e.Log)})
	eng := Caller{UserID: "eng", Tenant: "default", Scope: "default", Permissions: map[string]bool{PermEngineer: true}}
	ok := func(op string, payload any) map[string]any {
		t.Helper()
		m, err := call(t, svc, eng, op, payload)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return m
	}
	waitJob := func(id any) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Minute)
		for {
			j := ok("get_job", map[string]any{"id": id})
			if j["state"] == "completed" {
				return
			}
			if j["state"] == "failed" || time.Now().After(deadline) {
				t.Fatalf("job: %v", j)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	scID := e.Network.DefaultScenario
	od := ok("get_od", map[string]any{"scenario_id": scID})
	zones := od["zones"].([]any)
	t.Logf("OD preview: %d zones, %.0f trips, %v", len(zones), od["total"], od["note"])
	if len(zones) < 5 || od["total"].(float64) < 100 {
		t.Fatalf("OD preview too small: %d zones", len(zones))
	}
	// Edit: double one cell and save.
	z0, z1 := zones[0].(map[string]any)["id"].(string), zones[1].(map[string]any)["id"].(string)
	sc := ok("get_scenario", map[string]any{"id": scID})
	up := ok("update_od", map[string]any{"scenario_id": scID, "revision": sc["revision"], "cells": []map[string]any{{"from": z0, "to": z1, "trips_per_hour": 50}}})
	if up["changed"].(float64) != 1 {
		t.Fatalf("update_od: %v", up)
	}
	sc = ok("get_scenario", map[string]any{"id": scID})
	job := ok("regenerate_demand", map[string]any{"scenario_id": scID, "revision": sc["revision"], "method": "od", "load_test": true})
	waitJob(job["id"])
	sc = ok("get_scenario", map[string]any{"id": scID})
	d := sc["demand"].(map[string]any)
	if d["method"] != "od" || d["od_file"] == "" {
		t.Fatalf("demand after OD regeneration: %v", d)
	}
	// Run it.
	run, err := sessions.Start(ctx, "default", "default", scID, "eng", session.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		r, _ := e.Store.GetRun(ctx, "default", "default", run.ID)
		if r.State == model.RunCompleted || r.State == model.RunFailed {
			if r.State != model.RunCompleted {
				t.Fatalf("OD run: %s", r.Error)
			}
			t.Logf("OD demand run: %d trips, delay %.1f s", r.Summary.Trips, r.Summary.MeanDelayS)
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	// Counts: the busiest links' run volumes, scaled up by 30%.
	res := ok("get_results", map[string]any{"run_id": run.ID})
	var csv strings.Builder
	csv.WriteString("kind,site,start,minutes,count\n")
	beginS := int(sc["demand"].(map[string]any)["trips"].(float64)*0) + 7*3600
	for i, l := range res["links"].([]any) {
		if i >= 15 {
			break
		}
		lt := l.(map[string]any)
		fmt.Fprintf(&csv, "edge,%s,%02d:%02d,60,%.0f\n", lt["edge"], beginS/3600, beginS%3600/60, lt["volume_vph"].(float64)*1.3+20)
	}
	csv.WriteString("edge,nonexistent,07:00,60,10\n")
	imp := ok("import_counts", map[string]any{"scenario_id": scID, "revision": sc["revision"], "csv": csv.String(), "replace": true})
	if imp["imported"].(float64) < 5 || len(imp["problems"].([]any)) != 1 {
		t.Fatalf("import counts: %v", imp)
	}
	sc = ok("get_scenario", map[string]any{"id": scID})
	cj := ok("calibrate_demand", map[string]any{"scenario_id": scID, "revision": sc["revision"]})
	waitJob(cj["id"])
	sc = ok("get_scenario", map[string]any{"id": scID})
	cal := sc["demand"].(map[string]any)["calibration"].(map[string]any)
	t.Logf("calibration: GEH<5 %.0f%% -> %.0f%%, vehicles %.0f -> %.0f", cal["geh_under5_before_pct"], cal["geh_under5_after_pct"], cal["vehicles_in"], cal["vehicles_out"])
	if cal["geh_under5_after_pct"].(float64) < cal["geh_under5_before_pct"].(float64) || cal["vehicles_out"].(float64) <= cal["vehicles_in"].(float64) {
		t.Fatalf("calibration did not improve the fit: %v", cal)
	}
	rep := ok("calibration_report", map[string]any{"run_id": run.ID})
	t.Logf("report for the uncalibrated run: %.0f%% under GEH 5", rep["geh_under5_pct"])
	if len(rep["rows"].([]any)) < 5 {
		t.Fatalf("report rows: %v", rep)
	}
}

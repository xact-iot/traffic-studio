package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"traffic-studio/internal/demand"
	"traffic-studio/internal/model"
	"traffic-studio/internal/odm"
	"traffic-studio/internal/osm"
	"traffic-studio/internal/sumonet"
)

// RegenerateDemand generates new quick-method demand for a scenario from
// its effective settings (DEM-01, DEM-02, DEM-10): time window, vehicle
// mix, through share, target v/c, profile and seed. With loadTest it also
// finds the stable demand level in SUMO, as on import. It returns the new
// demand settings; the caller stores them in a new scenario revision.
func (im *Importer) RegenerateDemand(ctx context.Context, n *model.Network, sc *model.Scenario, loadTest bool, step func(name, state, detail string)) (model.DemandSettings, string, error) {
	d := sc.Demand
	verDir := im.Layout.Version(n.Tenant, n.Scope, n.ID, sc.VersionNumber)
	netPath := filepath.Join(verDir, "network.net.xml")
	set := "s" + strings.ReplaceAll(sc.ID, "-", "")[:12]
	demDir := im.Layout.Demand(n.Tenant, n.Scope, n.ID, set, int(sc.Revision)+1)
	if err := os.MkdirAll(demDir, 0o750); err != nil {
		return d, "", err
	}
	step("generate", "running", "")
	net, err := sumonet.ReadFile(netPath)
	if err != nil {
		return d, "", err
	}
	begin, measure, err := sc.StartSeconds()
	if err != nil {
		return d, "", err
	}
	opts := demand.Options{BeginS: begin, EndS: measure + sc.DurationS, MeasureS: measure, Scale: d.Scale,
		ThroughFrac: d.ThroughFrac, TargetVC: d.TargetVC, Mix: d.Mix, Seed: d.Seed, Profile: d.Profile}
	landuse, attractors, err := osm.ReadLanduse(filepath.Join(im.Layout.Source(n.Tenant, n.Scope, n.ID), "source.osm.xml"))
	if err != nil {
		im.Log.Warn("land use unreadable; demand uses road classes only", "err", err)
	}
	typesPath := filepath.Join(demDir, "vtypes.add.xml")
	if err := demand.WriteTypeList(typesPath, demand.TypesWith(d.Types)); err != nil {
		return d, "", err
	}
	tripsPath := filepath.Join(demDir, "trips.xml")
	var trips int
	if d.Method == "od" {
		// Gravity-model OD demand, or the user's edited matrix (DEM-03, 08).
		var m *odm.Matrix
		if d.ODFile != "" {
			if abs, err := im.Layout.Resolve(n.Tenant, n.Scope, n.ID, d.ODFile); err == nil {
				m, _ = odm.Load(abs)
			}
		}
		if m == nil || m.BeginS != begin || len(m.Trips) != (opts.EndS-begin+899)/900 {
			buildings, _ := osm.ReadBuildings(filepath.Join(im.Layout.Source(n.Tenant, n.Scope, n.ID), "source.osm.xml"))
			m, err = odm.Build(net, landuse, attractors, buildings, odm.Options{BeginS: begin, EndS: opts.EndS, MeasureS: measure, ThroughFrac: d.ThroughFrac,
				TargetVC: d.TargetVC, Profile: d.Profile, Scale: d.Scale, CellM: d.ODCellM, BetaPerMin: d.ODBeta})
			if err != nil {
				return d, "", err
			}
		}
		odPath := filepath.Join(demDir, "od.json.gz")
		if err := m.Save(odPath); err != nil {
			return d, "", err
		}
		d.ODFile = im.Layout.Rel(n.Tenant, n.Scope, n.ID, odPath)
		if trips, err = m.WriteTrips(tripsPath, d.Mix, d.Seed); err != nil {
			return d, "", err
		}
		step("generate", "done", fmt.Sprintf("%d trips from an OD matrix of %d zones (%s)", trips, len(m.Zones), m.Note))
	} else {
		gen, err := demand.Generate(net, landuse, attractors, opts, tripsPath)
		if err != nil {
			return d, "", err
		}
		trips = gen.Trips
		step("generate", "done", fmt.Sprintf("%d trips (%s peak)", gen.Trips, gen.Period))
	}
	step("route", "running", "")
	routesPath := filepath.Join(demDir, "routes.rou.xml")
	routed, err := demand.Route(ctx, im.Tools, netPath, tripsPath, typesPath, routesPath, demDir, opts)
	if err != nil {
		return d, logOf(err), err
	}
	if routed == 0 {
		return d, "", errors.New("no trip could be routed")
	}
	step("route", "done", fmt.Sprintf("%d vehicles routed", routed))
	kept := routed
	d.CapacityFactor = 1
	if loadTest {
		step("load_test", "running", "")
		inters, _ := im.Store.ListIntersections(ctx, mustVersionID(ctx, im, n, sc.VersionNumber))
		estimate, err := demand.EstimateCapacity(routesPath, net, demand.LaneGreenShares(inters, sc.Timing), d.TargetVC, opts.BeginS, opts.EndS)
		if err != nil {
			return d, "", err
		}
		cal, err := demand.Calibrate(ctx, routesPath, estimate.Factor*0.5, demand.LoadTestConfig{
			Tools: im.Tools, NetPath: netPath, Additional: []string{typesPath}, BeginS: begin, EvalEndS: measure + min(sc.DurationS, 1800), Dir: demDir,
		})
		if err != nil {
			return d, "", fmt.Errorf("demand load test: %w", err)
		}
		writeJSON(filepath.Join(demDir, "calibration.json"), cal)
		d.CapacityFactor, kept = cal.Factor, cal.Kept
		step("load_test", "done", cal.Message)
	}
	d.TripsFile = im.Layout.Rel(n.Tenant, n.Scope, n.ID, tripsPath)
	d.RoutesFile = im.Layout.Rel(n.Tenant, n.Scope, n.ID, routesPath)
	d.Trips, d.Vehicles = trips, kept
	d.Calibrated, d.Calibration = false, nil
	return d, "", nil
}

func mustVersionID(ctx context.Context, im *Importer, n *model.Network, num int) string {
	v, err := im.Store.GetVersion(ctx, n.ID, num)
	if err != nil {
		return ""
	}
	return v.ID
}

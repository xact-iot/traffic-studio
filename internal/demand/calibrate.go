package demand

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"time"

	"traffic-studio/internal/sumotools"
)

// LoadTest describes one SUMO run used to check whether a demand level runs
// without gridlock.
type LoadTest struct {
	Factor    float64 `json:"factor"`
	Loaded    int     `json:"loaded"`
	Inserted  int     `json:"inserted"`
	Running   int     `json:"running"`
	Waiting   int     `json:"waiting"`
	Teleports int     `json:"teleports"`
	WallS     float64 `json:"wall_s"`
	OK        bool    `json:"ok"`
	Reason    string  `json:"reason,omitempty"`
}

// CalibrationResult is the outcome of the load-test search.
type CalibrationResult struct {
	Factor  float64    `json:"factor"`
	Tests   []LoadTest `json:"tests"`
	Stable  bool       `json:"stable"`
	Kept    int        `json:"vehicles"`
	Message string     `json:"message"`
}

// LoadTestConfig holds the SUMO inputs for load tests.
type LoadTestConfig struct {
	Tools       *sumotools.Tools
	NetPath     string
	Additional  []string
	BeginS      int
	EvalEndS    int
	Dir         string
	MaxWall     time.Duration
	MaxTeleport float64 // teleports / inserted
	MaxWaiting  float64 // waiting to insert / loaded
	Safety      float64 // applied to the highest stable factor
}

// Calibrate searches for the largest share of the routed demand (as nested
// subsets of vehicles, so no re-routing is needed) that runs in SUMO without
// gridlock, then applies a safety margin. routesPath is rewritten with the
// chosen subset; the full demand is kept alongside as *.full.xml.
func Calibrate(ctx context.Context, routesPath string, start float64, c LoadTestConfig) (CalibrationResult, error) {
	var res CalibrationResult
	if c.MaxWall == 0 {
		c.MaxWall = 60 * time.Second
	}
	if c.MaxTeleport == 0 {
		c.MaxTeleport = 0.01
	}
	if c.MaxWaiting == 0 {
		c.MaxWaiting = 0.02
	}
	if c.Safety == 0 {
		c.Safety = 0.9
	}
	full := routesPath + ".full.xml"
	if err := os.Rename(routesPath, full); err != nil {
		return res, err
	}
	test := func(f float64) (LoadTest, error) {
		lt := LoadTest{Factor: f}
		trial := filepath.Join(c.Dir, fmt.Sprintf("loadtest-%.3f.rou.xml", f))
		defer os.Remove(trial)
		if _, err := subset(full, trial, f); err != nil {
			return lt, err
		}
		stats := trial + ".stats.xml"
		defer os.Remove(stats)
		args := []string{"--net-file", c.NetPath, "--route-files", trial, "--begin", fmt.Sprint(c.BeginS), "--end", fmt.Sprint(c.EvalEndS),
			"--step-length", "1", "--no-step-log", "--ignore-route-errors", "--no-warnings", "--time-to-teleport", "120",
			"--statistic-output", stats}
		if len(c.Additional) > 0 {
			args = append(args, "--additional-files", join(c.Additional))
		}
		started := time.Now()
		err := c.Tools.Run(ctx, "sumo", args, c.Dir, trial+".log", c.MaxWall)
		os.Remove(trial + ".log")
		lt.WallS = time.Since(started).Seconds()
		if err != nil {
			if ctx.Err() != nil {
				return lt, ctx.Err()
			}
			lt.Reason = "load test did not finish in time (gridlock)"
			return lt, nil
		}
		st, err := readStatistics(stats)
		if err != nil {
			return lt, err
		}
		lt.Loaded, lt.Inserted, lt.Running, lt.Waiting, lt.Teleports = st.Vehicles.Loaded, st.Vehicles.Inserted, st.Vehicles.Running, st.Vehicles.Waiting, st.Teleports.Total
		switch {
		case lt.Inserted == 0:
			lt.Reason = "no vehicle could enter"
		case float64(lt.Teleports) > c.MaxTeleport*float64(lt.Inserted):
			lt.Reason = fmt.Sprintf("%d teleports (jams)", lt.Teleports)
		case float64(lt.Waiting) > c.MaxWaiting*float64(lt.Loaded):
			lt.Reason = fmt.Sprintf("%d vehicles could not enter the network", lt.Waiting)
		default:
			lt.OK = true
		}
		return lt, nil
	}

	lo, hi := 0.0, 1.0
	f := start
	if f <= 0 || f > 1 {
		f = 1
	}
	for i := 0; i < 5; i++ {
		lt, err := test(f)
		if err != nil {
			return res, err
		}
		res.Tests = append(res.Tests, lt)
		if lt.OK {
			lo = f
		} else {
			hi = f
		}
		if lo == 1 || hi-lo < 0.04 {
			break
		}
		if lo == 0 {
			f = hi * 0.5
		} else {
			f = (lo + hi) / 2
		}
	}
	if lo > 0 {
		res.Stable = true
		res.Factor = lo * c.Safety
		if lo == 1 {
			res.Factor = 1
		}
		res.Message = fmt.Sprintf("Demand set to %.0f%% of the generated level, the highest share that ran without gridlock in a SUMO load test.", res.Factor*100)
	} else {
		res.Factor = f * 0.5
		res.Message = fmt.Sprintf("No tested demand level ran without gridlock; demand set to %.0f%% of the generated level. Check the network health report.", res.Factor*100)
	}
	n, err := subset(full, routesPath, res.Factor)
	res.Kept = n
	return res, err
}

func join(list []string) string {
	out := ""
	for i, s := range list {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

// subset writes the vehicles whose ID hashes below f. Lower factors give
// subsets of higher ones, so load tests compare nested demands.
func subset(src, dst string, f float64) (int, error) {
	if err := copyFile(src, dst); err != nil {
		return 0, err
	}
	if f >= 1 {
		return CountVehicles(dst)
	}
	return filterVehiclesByID(dst, func(id string) bool { return idFraction(id) < f })
}

// idFraction maps a vehicle ID to [0, 1). The FNV hash is passed through
// a 64-bit finalizer (splitmix64): FNV's top bits barely depend on the last
// characters, so sequential IDs (t0, t1, ..., in departure order) would be
// kept or dropped in runs of a hundred, leaving gaps of several minutes in
// the demand.
func idFraction(id string) float64 {
	h := fnv.New64a()
	h.Write([]byte(id))
	z := h.Sum64()
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	z ^= z >> 31
	return float64(z>>11) / float64(uint64(1)<<53)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

type statistics struct {
	Vehicles struct {
		Loaded   int `xml:"loaded,attr"`
		Inserted int `xml:"inserted,attr"`
		Running  int `xml:"running,attr"`
		Waiting  int `xml:"waiting,attr"`
	} `xml:"vehicles"`
	Teleports struct {
		Total int `xml:"total,attr"`
	} `xml:"teleports"`
	Safety struct {
		Collisions int `xml:"collisions,attr"`
	} `xml:"safety"`
	Performance struct {
		RealTimeFactor float64 `xml:"realTimeFactor,attr"`
	} `xml:"performance"`
}

func readStatistics(path string) (statistics, error) {
	var st statistics
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if err := xml.Unmarshal(b, &st); err != nil {
		return st, errors.New("unreadable SUMO statistics output")
	}
	return st, nil
}

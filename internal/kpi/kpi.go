// Package kpi computes run results from SUMO outputs (KPI-01, RES-01).
package kpi

import (
	"bufio"
	"compress/gzip"
	"encoding/xml"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"traffic-studio/internal/model"
)

// Trip is one tripinfo record.
type Trip struct {
	Depart     float64
	Duration   float64
	Length     float64
	TimeLoss   float64
	Waiting    float64
	VType      string
	Unfinished bool
	// Emissions (mg) when the scenario enables SUMO's emissions device.
	CO2, NOx, PMx, Fuel float64
}

// ReadTripinfo reads a tripinfo file leniently: a file cut short by a SUMO
// crash yields the trips read before the damage (partial results, SIM-07).
func ReadTripinfo(path string) (trips []Trip, partial bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	var r io.Reader = bufio.NewReaderSize(f, 1<<20)
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, true, nil // empty or cut short before the gzip header
		}
		defer gz.Close()
		r = gz
	}
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return trips, false, nil
		}
		if err != nil {
			return trips, true, nil
		}
		s, ok := tok.(xml.StartElement)
		if ok && s.Name.Local == "emissions" && len(trips) > 0 {
			t := &trips[len(trips)-1]
			for _, a := range s.Attr {
				v, _ := strconv.ParseFloat(a.Value, 64)
				switch a.Name.Local {
				case "CO2_abs":
					t.CO2 = v
				case "NOx_abs":
					t.NOx = v
				case "PMx_abs":
					t.PMx = v
				case "fuel_abs":
					t.Fuel = v
				}
			}
			continue
		}
		if !ok || s.Name.Local != "tripinfo" {
			continue
		}
		var t Trip
		for _, a := range s.Attr {
			v, _ := strconv.ParseFloat(a.Value, 64)
			switch a.Name.Local {
			case "depart":
				t.Depart = v
			case "duration":
				t.Duration = v
			case "routeLength":
				t.Length = v
			case "timeLoss":
				t.TimeLoss = v
			case "waitingTime":
				t.Waiting = v
			case "vType":
				t.VType = a.Value
			case "arrival":
				t.Unfinished = v < 0
			}
		}
		trips = append(trips, t)
	}
}

// Statistics holds SUMO's statistic-output values.
type Statistics struct {
	Loaded, Inserted, Running, Waiting int
	Teleports, Collisions              int
}

// ReadStatistics reads SUMO's statistic-output file.
func ReadStatistics(path string) (Statistics, error) {
	var raw struct {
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
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Statistics{}, err
	}
	if err := xml.Unmarshal(b, &raw); err != nil {
		return Statistics{}, err
	}
	return Statistics{raw.Vehicles.Loaded, raw.Vehicles.Inserted, raw.Vehicles.Running, raw.Vehicles.Waiting, raw.Teleports.Total, raw.Safety.Collisions}, nil
}

// Summarise computes the run summary for trips departing in the measurement
// window, excluding warm-up (KPI-09). Unfinished trips (still travelling at
// the end) count towards VKT/VHT and delay but not travel time statistics.
func Summarise(trips []Trip, st Statistics, measureFrom, measureTo int) model.RunSummary {
	s := model.RunSummary{
		MeasureFromS: measureFrom, MeasureToS: measureTo,
		Loaded: st.Loaded, Inserted: st.Inserted, Running: st.Running, Waiting: st.Waiting,
		Teleports: st.Teleports, Collisions: st.Collisions,
	}
	var durations []float64
	var sumDur, sumLoss, sumWait, sumLen float64
	for _, t := range trips {
		if t.Depart < float64(measureFrom) || t.Depart >= float64(measureTo) {
			continue
		}
		s.CO2Kg += t.CO2 / 1e6
		s.NOxG += t.NOx / 1e3
		s.PMxG += t.PMx / 1e3
		s.FuelL += t.Fuel / 1e3 / 745 // petrol-equivalent litres
		s.VKT += t.Length / 1000
		s.VHT += t.Duration / 3600
		s.TotalDelayH += t.TimeLoss / 3600
		if t.Unfinished {
			continue
		}
		s.Arrived++
		durations = append(durations, t.Duration)
		sumDur += t.Duration
		sumLoss += t.TimeLoss
		sumWait += t.Waiting
		sumLen += t.Length
	}
	s.Trips = len(durations)
	if s.Trips > 0 {
		n := float64(s.Trips)
		s.MeanTravelTimeS = round1(sumDur / n)
		s.MeanDelayS = round1(sumLoss / n)
		s.MeanWaitingS = round1(sumWait / n)
		if sumDur > 0 {
			s.MeanSpeedKMH = round1(sumLen / sumDur * 3.6)
		}
		sort.Float64s(durations)
		s.P85TravelTimeS = round1(durations[int(math.Ceil(0.85*n))-1])
	}
	s.VKT, s.VHT, s.TotalDelayH = round1(s.VKT), round1(s.VHT), round1(s.TotalDelayH)
	s.CO2Kg, s.NOxG, s.PMxG, s.FuelL = round1(s.CO2Kg), round1(s.NOxG), round1(s.PMxG*10)/10, round1(s.FuelL)
	if st.Inserted > 0 && float64(st.Teleports) > 0.005*float64(st.Inserted) {
		s.DataQualityNotes = append(s.DataQualityNotes, strconv.Itoa(st.Teleports)+" vehicles were teleported out of jams; check the network at the jam locations.")
	}
	if st.Loaded > 0 && float64(st.Waiting) > 0.02*float64(st.Loaded) {
		s.DataQualityNotes = append(s.DataQualityNotes, strconv.Itoa(st.Waiting)+" vehicles were still waiting to enter the network at the end; demand exceeds entry capacity.")
	}
	if st.Collisions > 0 {
		s.DataQualityNotes = append(s.DataQualityNotes, strconv.Itoa(st.Collisions)+" collisions were detected by SUMO.")
	}
	return s
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

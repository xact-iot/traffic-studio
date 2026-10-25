// Package report writes PDF reports for runs and comparisons (RES-07)
// with the same PDF engine as XACT's reporting (go-pdf/fpdf): text, KPI
// tables, line and bar charts, and a network map coloured by a measure.
package report

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
)

// Palette (RGB) shared by charts and maps.
var Palette = [][3]int{{37, 99, 235}, {234, 88, 12}, {22, 163, 74}, {147, 51, 234}, {219, 39, 119}, {13, 148, 136}}

// Doc is a report being written.
type Doc struct {
	pdf   *fpdf.Fpdf
	tr    func(string) string
	title string
	w     float64 // content width (mm)
	left  float64
}

// New starts an A4 portrait report.
func New(title, subtitle string, generated time.Time, footer string) *Doc {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(16, 16, 16)
	pdf.SetAutoPageBreak(true, 18)
	pdf.SetTitle(title, true)
	pdf.SetCreator("Traffic Studio", true)
	pdf.AliasNbPages("{nb}")
	d := &Doc{pdf: pdf, title: title, left: 16}
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	d.tr = func(s string) string { return tr(clean(s)) }
	d.w, _ = pdf.GetPageSize()
	d.w -= 32
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("Helvetica", "", 7.5)
		pdf.SetTextColor(110, 110, 110)
		pdf.CellFormat(d.w/2, 5, d.tr(footer), "", 0, "L", false, 0, "")
		pdf.CellFormat(d.w/2, 5, fmt.Sprintf("Page %d of {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
	})
	pdf.AddPage()
	pdf.SetFont("Helvetica", "B", 18)
	pdf.SetTextColor(17, 24, 39)
	pdf.MultiCell(d.w, 8, d.tr(title), "", "L", false)
	if subtitle != "" {
		pdf.SetFont("Helvetica", "", 10.5)
		pdf.SetTextColor(75, 85, 99)
		pdf.MultiCell(d.w, 5.5, d.tr(subtitle), "", "L", false)
	}
	pdf.SetFont("Helvetica", "", 8.5)
	pdf.SetTextColor(110, 110, 110)
	pdf.CellFormat(d.w, 5, d.tr("Generated "+generated.Format("2 January 2006 15:04 MST")), "", 1, "L", false, 0, "")
	pdf.Ln(3)
	return d
}

// clean replaces characters outside Windows-1252, which the core fonts use.
func clean(s string) string {
	return strings.NewReplacer("→", "->", "≥", ">=", "≤", "<=", "−", "-", "Δ", "delta ", "≈", "~", "✓", "yes", "✗", "no").Replace(s)
}

// Bytes finishes the document.
func (d *Doc) Bytes() ([]byte, error) {
	var b bytes.Buffer
	if err := d.pdf.Output(&b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// need starts a new page unless h mm remain.
func (d *Doc) need(h float64) {
	_, ph := d.pdf.GetPageSize()
	if d.pdf.GetY()+h > ph-20 {
		d.pdf.AddPage()
	}
}

// Heading writes a section heading.
func (d *Doc) Heading(text string) {
	d.need(45) // keep a heading with the start of its section
	d.pdf.Ln(2)
	d.pdf.SetFont("Helvetica", "B", 12.5)
	d.pdf.SetTextColor(17, 24, 39)
	d.pdf.CellFormat(d.w, 7, d.tr(text), "", 1, "L", false, 0, "")
	d.pdf.SetDrawColor(209, 213, 219)
	d.pdf.SetLineWidth(0.3)
	y := d.pdf.GetY()
	d.pdf.Line(d.left, y, d.left+d.w, y)
	d.pdf.Ln(2)
}

// Para writes a paragraph.
func (d *Doc) Para(text string) {
	d.pdf.SetFont("Helvetica", "", 9.5)
	d.pdf.SetTextColor(31, 41, 55)
	d.pdf.MultiCell(d.w, 4.8, d.tr(text), "", "L", false)
	d.pdf.Ln(1.5)
}

// Note writes small grey text.
func (d *Doc) Note(text string) {
	d.pdf.SetFont("Helvetica", "I", 8)
	d.pdf.SetTextColor(107, 114, 128)
	d.pdf.MultiCell(d.w, 4, d.tr(text), "", "L", false)
	d.pdf.Ln(1)
}

// KeyValues writes a two-column list.
func (d *Doc) KeyValues(rows [][2]string) {
	kw := d.w * 0.32
	for _, r := range rows {
		d.pdf.SetFont("Helvetica", "B", 9)
		d.pdf.SetTextColor(55, 65, 81)
		lines := d.pdf.SplitText(d.tr(r[1]), d.w-kw)
		d.need(float64(len(lines))*4.6 + 1)
		y := d.pdf.GetY()
		key := d.tr(r[0])
		for d.pdf.GetStringWidth(key) > kw-2 && len(key) > 3 {
			key = key[:len(key)-2] + "."
		}
		d.pdf.CellFormat(kw, 4.6, key, "", 0, "L", false, 0, "")
		d.pdf.SetFont("Helvetica", "", 9)
		d.pdf.SetTextColor(31, 41, 55)
		d.pdf.SetXY(d.left+kw, y)
		d.pdf.MultiCell(d.w-kw, 4.6, d.tr(r[1]), "", "L", false)
	}
	d.pdf.Ln(2)
}

// Table writes a table; widths are relative. Columns after the first are
// right-aligned. highlight marks cells (row, col) in green or red.
func (d *Doc) Table(header []string, rows [][]string, widths []float64, highlight map[[2]int]int) {
	total := 0.0
	for _, w := range widths {
		total += w
	}
	cw := make([]float64, len(widths))
	for i, w := range widths {
		cw[i] = d.w * w / total
	}
	drawHeader := func() {
		d.pdf.SetFont("Helvetica", "B", 8.5)
		d.pdf.SetFillColor(243, 244, 246)
		d.pdf.SetTextColor(55, 65, 81)
		d.pdf.SetDrawColor(229, 231, 235)
		for i, h := range header {
			align := "R"
			if i == 0 {
				align = "L"
			}
			txt := d.tr(h)
			for d.pdf.GetStringWidth(txt) > cw[i]-1.5 && len(txt) > 3 {
				txt = txt[:len(txt)-2] + "."
			}
			d.pdf.CellFormat(cw[i], 6, txt, "B", 0, align, true, 0, "")
		}
		d.pdf.Ln(-1)
	}
	d.need(14)
	drawHeader()
	d.pdf.SetFont("Helvetica", "", 8.5)
	for ri, row := range rows {
		_, ph := d.pdf.GetPageSize()
		if d.pdf.GetY()+5.5 > ph-20 {
			d.pdf.AddPage()
			drawHeader()
			d.pdf.SetFont("Helvetica", "", 8.5)
		}
		for i := range header {
			v := ""
			if i < len(row) {
				v = row[i]
			}
			align := "R"
			if i == 0 {
				align = "L"
			}
			d.pdf.SetTextColor(31, 41, 55)
			switch highlight[[2]int{ri, i}] {
			case 1:
				d.pdf.SetTextColor(21, 128, 61)
			case -1:
				d.pdf.SetTextColor(185, 28, 28)
			}
			txt := d.tr(v)
			for d.pdf.GetStringWidth(txt) > cw[i]-1.5 && len(txt) > 3 {
				txt = txt[:len(txt)-2] + "."
			}
			d.pdf.CellFormat(cw[i], 5.2, txt, "B", 0, align, false, 0, "")
		}
		d.pdf.Ln(-1)
	}
	d.pdf.Ln(3)
}

// Series is one line of a chart.
type Series struct {
	Name   string
	Values []float64
}

// niceStep picks a round axis step.
func niceStep(span float64, n int) float64 {
	if span <= 0 {
		return 1
	}
	raw := span / float64(n)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*mag {
			return m * mag
		}
	}
	return 10 * mag
}

// LineChart draws series over time. xLabel formats the x value of index i.
func (d *Doc) LineChart(title, unit string, series []Series, xLabel func(i int) string, height float64) {
	n := 0
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range series {
		n = max(n, len(s.Values))
		for _, v := range s.Values {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	if n < 2 {
		return
	}
	lo = math.Min(lo, 0)
	if hi <= lo {
		hi = lo + 1
	}
	step := niceStep(hi-lo, 4)
	hi = math.Ceil(hi/step) * step
	d.need(height + 16)
	d.pdf.SetFont("Helvetica", "B", 9.5)
	d.pdf.SetTextColor(31, 41, 55)
	d.pdf.CellFormat(d.w, 5, d.tr(title), "", 1, "L", false, 0, "")
	x0, y0 := d.left+14, d.pdf.GetY()+2
	w, h := d.w-16, height
	d.pdf.SetFont("Helvetica", "", 7)
	d.pdf.SetTextColor(107, 114, 128)
	d.pdf.SetLineWidth(0.15)
	for v := lo; v <= hi+step/2; v += step {
		y := y0 + h - (v-lo)/(hi-lo)*h
		d.pdf.SetDrawColor(229, 231, 235)
		d.pdf.Line(x0, y, x0+w, y)
		d.pdf.SetXY(d.left, y-2)
		d.pdf.CellFormat(13, 4, fmtNum(v), "", 0, "R", false, 0, "")
	}
	ticks := 6
	for t := 0; t <= ticks; t++ {
		i := int(math.Round(float64(t) * float64(n-1) / float64(ticks)))
		x := x0 + float64(i)/float64(n-1)*w
		d.pdf.SetXY(x-10, y0+h+0.5)
		d.pdf.CellFormat(20, 4, d.tr(xLabel(i)), "", 0, "C", false, 0, "")
	}
	d.pdf.SetLineWidth(0.5)
	for si, s := range series {
		c := Palette[si%len(Palette)]
		d.pdf.SetDrawColor(c[0], c[1], c[2])
		for i := 1; i < len(s.Values); i++ {
			xa := x0 + float64(i-1)/float64(n-1)*w
			xb := x0 + float64(i)/float64(n-1)*w
			ya := y0 + h - (s.Values[i-1]-lo)/(hi-lo)*h
			yb := y0 + h - (s.Values[i]-lo)/(hi-lo)*h
			d.pdf.Line(xa, ya, xb, yb)
		}
	}
	d.pdf.SetY(y0 + h + 5)
	d.legend(series, unit)
}

func (d *Doc) legend(series []Series, unit string) {
	d.pdf.SetFont("Helvetica", "", 7.5)
	x := d.left + 14
	y := d.pdf.GetY()
	for si, s := range series {
		c := Palette[si%len(Palette)]
		label := d.tr(s.Name)
		lw := d.pdf.GetStringWidth(label) + 9
		if x+lw > d.left+d.w-34 {
			x, y = d.left+14, y+4.5
		}
		d.pdf.SetFillColor(c[0], c[1], c[2])
		d.pdf.Rect(x, y+1.2, 4, 1.6, "F")
		d.pdf.SetTextColor(55, 65, 81)
		d.pdf.SetXY(x+5, y)
		d.pdf.CellFormat(lw-5, 4, label, "", 0, "L", false, 0, "")
		x += lw
	}
	if unit != "" {
		d.pdf.SetTextColor(107, 114, 128)
		d.pdf.SetXY(d.left+d.w-32, d.pdf.GetY())
		d.pdf.CellFormat(30, 4, d.tr(unit), "", 0, "R", false, 0, "")
	}
	d.pdf.SetY(y + 7)
}

// Bar is one bar of a bar chart.
type Bar struct {
	Label  string
	Values []float64 // one per series
}

// BarChart draws horizontal grouped bars.
func (d *Doc) BarChart(title, unit string, names []string, bars []Bar) {
	if len(bars) == 0 {
		return
	}
	hi := 0.0
	for _, b := range bars {
		for _, v := range b.Values {
			hi = math.Max(hi, v)
		}
	}
	if hi <= 0 {
		hi = 1
	}
	k := 1
	for _, b := range bars {
		k = max(k, len(b.Values))
	}
	rowH := 2.2*float64(k) + 1.8
	d.need(float64(len(bars))*rowH + 14)
	d.pdf.SetFont("Helvetica", "B", 9.5)
	d.pdf.SetTextColor(31, 41, 55)
	d.pdf.CellFormat(d.w, 5, d.tr(title), "", 1, "L", false, 0, "")
	lw := d.w * 0.36
	x0 := d.left + lw
	w := d.w - lw - 14
	for _, b := range bars {
		y := d.pdf.GetY()
		d.pdf.SetFont("Helvetica", "", 7.5)
		d.pdf.SetTextColor(55, 65, 81)
		label := d.tr(b.Label)
		for d.pdf.GetStringWidth(label) > lw-2 && len(label) > 3 {
			label = label[:len(label)-2] + "."
		}
		d.pdf.SetXY(d.left, y+(rowH-4)/2)
		d.pdf.CellFormat(lw-2, 4, label, "", 0, "R", false, 0, "")
		for si, v := range b.Values {
			c := Palette[si%len(Palette)]
			d.pdf.SetFillColor(c[0], c[1], c[2])
			bw := math.Max(0.3, v/hi*w)
			d.pdf.Rect(x0, y+0.9+float64(si)*2.2, bw, 1.8, "F")
			d.pdf.SetFont("Helvetica", "", 6.5)
			d.pdf.SetXY(x0+bw+0.8, y+0.5+float64(si)*2.2)
			d.pdf.CellFormat(12, 2.6, fmtNum(v), "", 0, "L", false, 0, "")
		}
		d.pdf.SetY(y + rowH)
	}
	d.pdf.Ln(1)
	if len(names) > 1 || unit != "" {
		var s []Series
		for _, n := range names {
			s = append(s, Series{Name: n})
		}
		d.legend(s, unit)
	}
}

// MapEdge is a road to draw: its shape in lon/lat, width class and colour.
type MapEdge struct {
	Shape [][2]float64
	Lanes int
	Color [3]int
}

// MapMarker is a labelled point.
type MapMarker struct {
	Lon, Lat float64
	Label    string
}

// Map draws roads within the content width; legend lists colour meanings.
func (d *Doc) Map(title string, edges []MapEdge, markers []MapMarker, legend []Series, legendColors [][3]int, attribution string) {
	if len(edges) == 0 {
		return
	}
	west, east, south, north := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, e := range edges {
		for _, p := range e.Shape {
			west, east = math.Min(west, p[0]), math.Max(east, p[0])
			south, north = math.Min(south, p[1]), math.Max(north, p[1])
		}
	}
	kx := math.Cos((south + north) / 2 * math.Pi / 180)
	wDeg, hDeg := (east-west)*kx, north-south
	if wDeg <= 0 || hDeg <= 0 {
		return
	}
	w := d.w
	h := w * hDeg / wDeg
	if h > 150 {
		h = 150
		w = h * wDeg / hDeg
	}
	d.need(h + 22)
	d.pdf.SetFont("Helvetica", "B", 9.5)
	d.pdf.SetTextColor(31, 41, 55)
	d.pdf.CellFormat(d.w, 5, d.tr(title), "", 1, "L", false, 0, "")
	x0 := d.left + (d.w-w)/2
	y0 := d.pdf.GetY() + 1
	d.pdf.SetDrawColor(229, 231, 235)
	d.pdf.SetLineWidth(0.2)
	d.pdf.Rect(x0, y0, w, h, "D")
	px := func(p [2]float64) (float64, float64) {
		return x0 + (p[0]-west)*kx/wDeg*w, y0 + (north-p[1])/hDeg*h
	}
	d.pdf.SetLineCapStyle("round")
	for _, e := range edges {
		d.pdf.SetDrawColor(e.Color[0], e.Color[1], e.Color[2])
		d.pdf.SetLineWidth(math.Min(1.4, 0.25+0.22*float64(max(1, e.Lanes))))
		for i := 1; i < len(e.Shape); i++ {
			xa, ya := px(e.Shape[i-1])
			xb, yb := px(e.Shape[i])
			d.pdf.Line(xa, ya, xb, yb)
		}
	}
	d.pdf.SetFont("Helvetica", "", 6.5)
	for _, m := range markers {
		x, y := px([2]float64{m.Lon, m.Lat})
		d.pdf.SetFillColor(17, 24, 39)
		d.pdf.Circle(x, y, 0.9, "F")
		if m.Label != "" {
			d.pdf.SetTextColor(17, 24, 39)
			d.pdf.SetXY(x+1.2, y-1.8)
			d.pdf.CellFormat(30, 3, d.tr(m.Label), "", 0, "L", false, 0, "")
		}
	}
	d.pdf.SetY(y0 + h + 1.5)
	d.pdf.SetFont("Helvetica", "", 7.5)
	x := d.left
	for i, l := range legend {
		c := legendColors[i]
		label := d.tr(l.Name)
		lw := d.pdf.GetStringWidth(label) + 9
		d.pdf.SetFillColor(c[0], c[1], c[2])
		d.pdf.Rect(x, d.pdf.GetY()+1.2, 4, 1.6, "F")
		d.pdf.SetTextColor(55, 65, 81)
		y := d.pdf.GetY()
		d.pdf.SetXY(x+5, y)
		d.pdf.CellFormat(lw-5, 4, label, "", 0, "L", false, 0, "")
		d.pdf.SetY(y)
		x += lw
	}
	d.pdf.Ln(4.5)
	if attribution != "" {
		d.Note(attribution)
	}
}

// fmtNum formats a number compactly.
func fmtNum(v float64) string {
	a := math.Abs(v)
	switch {
	case a >= 10000:
		return fmt.Sprintf("%.0fk", v/1000)
	case a >= 100 || v == math.Trunc(v):
		return fmt.Sprintf("%.0f", v)
	case a >= 10:
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

// Num formats a table value.
func Num(v float64, decimals int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	s := fmt.Sprintf("%.*f", decimals, v)
	// Thousands separators for the integer part.
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	out := b.String()
	if frac != "" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

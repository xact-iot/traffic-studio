package geo

// Driving side detection (IMP-09). Countries that drive on the left are
// matched by coarse bounding boxes. The boxes are deliberately approximate:
// the result is only a default that the user confirms or overrides in the
// import dialog, and the import records which value was used.

type countryBox struct {
	code string
	box  BBox
}

// Ordered so that small territories are tested before large neighbours.
var leftHandCountries = []countryBox{
	{"HK", BBox{113.8, 22.15, 114.45, 22.57}},
	{"MO", BBox{113.52, 22.1, 113.6, 22.22}},
	{"SG", BBox{103.6, 1.15, 104.1, 1.48}},
	{"MT", BBox{14.15, 35.78, 14.6, 36.1}},
	{"CY", BBox{32.2, 34.55, 34.65, 35.72}},
	{"LS", BBox{27.0, -30.7, 29.5, -28.55}},
	{"SZ", BBox{30.78, -27.33, 32.14, -25.7}},
	{"ZA", BBox{16.4, -34.9, 32.95, -22.1}},
	{"NA", BBox{11.7, -29.0, 25.3, -16.95}},
	{"BW", BBox{19.95, -26.95, 29.4, -17.75}},
	{"ZW", BBox{25.2, -22.45, 33.1, -15.6}},
	{"MZ", BBox{30.2, -26.9, 40.9, -10.45}},
	{"ZM", BBox{21.95, -18.1, 33.75, -8.2}},
	{"MW", BBox{32.65, -17.15, 35.95, -9.35}},
	{"TZ", BBox{29.3, -11.8, 40.5, -0.95}},
	{"KE", BBox{33.9, -4.75, 41.95, 5.05}},
	{"UG", BBox{29.55, -1.5, 35.05, 4.25}},
	{"MU", BBox{57.3, -20.55, 57.85, -19.95}},
	{"GB", BBox{-8.2, 49.85, 1.8, 60.9}},
	{"IE", BBox{-10.7, 51.4, -5.95, 55.45}},
	{"IN", BBox{68.1, 6.7, 97.4, 35.7}},
	{"LK", BBox{79.5, 5.9, 81.95, 9.9}},
	{"BD", BBox{88.0, 20.6, 92.7, 26.65}},
	{"NP", BBox{80.05, 26.35, 88.2, 30.45}},
	{"PK", BBox{60.85, 23.6, 77.85, 37.1}},
	{"TH", BBox{97.3, 5.6, 105.65, 20.5}},
	{"MY", BBox{99.6, 0.85, 119.3, 7.4}},
	{"ID", BBox{95.0, -11.0, 141.05, 6.1}},
	{"JP", BBox{122.9, 24.0, 146.0, 45.6}},
	{"AU", BBox{112.9, -43.75, 153.7, -10.6}},
	{"NZ", BBox{166.3, -47.4, 178.6, -34.35}},
	{"JM", BBox{-78.4, 17.7, -76.15, 18.55}},
	{"TT", BBox{-61.95, 10.0, -60.5, 11.4}},
	{"BS", BBox{-79.6, 20.9, -72.7, 27.3}},
	{"BB", BBox{-59.7, 13.0, -59.4, 13.35}},
	{"GY", BBox{-61.4, 1.15, -56.45, 8.6}},
	{"SR", BBox{-58.1, 1.8, -53.95, 6.05}},
	{"FJ", BBox{177.0, -19.2, 180.0, -16.0}},
}

// DrivingSide returns "left" or "right" for a point, and the matched country
// code for left-hand countries (empty for right-hand traffic).
func DrivingSide(p LonLat) (side, country string) {
	for _, c := range leftHandCountries {
		if c.box.Contains(p) {
			return "left", c.code
		}
	}
	return "right", ""
}

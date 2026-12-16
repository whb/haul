package track

import (
	"path/filepath"
	"testing"
)

const dataDir = `C:/code/haul/track 2026.01.01-2026.01.07`

func TestParseBothFormats(t *testing.T) {
	cases := []struct {
		path  string
		isXLS bool
	}{
		{filepath.Join(dataDir, "新能源厢式", "京ADH9251.xlsx"), false},
		{filepath.Join(dataDir, "配送重型半挂牵引", "京AUF757.xlsx"), true},
	}
	for _, c := range cases {
		f, err := ParseFile(c.path)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", filepath.Base(c.path), err)
		}
		got, err := isOLE2(c.path)
		if err != nil {
			t.Fatalf("isOLE2: %v", err)
		}
		if got != c.isXLS {
			t.Errorf("%s: isOLE2=%v want %v", filepath.Base(c.path), got, c.isXLS)
		}
		st := Summarize(f)
		if st.PointCount == 0 {
			t.Errorf("%s: no points", filepath.Base(c.path))
		}
		if f.Plate == "" {
			t.Errorf("%s: empty plate", filepath.Base(c.path))
		}
		t.Logf("%s plate=%s customer=%s points=%d start=%s end=%s dist=%.2fkm max=%d",
			f.SourceName, f.Plate, f.Customer, st.PointCount,
			st.Start.Format("2006-01-02 15:04:05"), st.End.Format("2006-01-02 15:04:05"),
			st.DistanceKm, st.MaxSpeed)
		p := f.Points[0]
		t.Logf("  first: seq=%d speed=%d dir=%s (%.6f,%.6f) addr=%.40s status=%q",
			p.Seq, p.Speed, p.Direction, p.Lng, p.Lat, p.Address, p.Status)
	}
}

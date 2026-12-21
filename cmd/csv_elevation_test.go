package cmd

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A track and three waypoints, made up for these tests.
const csvElevationGPX = `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.1" creator="test" xmlns="http://www.topografix.com/GPX/1/1">
  <wpt lat="25.000" lon="121.000"><ele>100</ele><name>A</name></wpt>
  <wpt lat="25.001" lon="121.000"><ele>110</ele><name>B</name></wpt>
  <wpt lat="25.002" lon="121.000"><ele>120</ele><name>C</name></wpt>
  <trk><name>T</name><trkseg>
    <trkpt lat="25.000" lon="121.000"><ele>100</ele><time>2026-01-01T00:00:00Z</time></trkpt>
    <trkpt lat="25.001" lon="121.000"><ele>110</ele><time>2026-01-01T00:01:00Z</time></trkpt>
    <trkpt lat="25.002" lon="121.000"><ele>120</ele><time>2026-01-01T00:02:00Z</time></trkpt>
  </trkseg></trk>
</gpx>`

// elevationServerWithGap answers every lookup with 1000 m plus the point's index, except the
// second point, for which it has no elevation and answers null.
func elevationServerWithGap(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var points [][]float64
		if err := json.NewDecoder(r.Body).Decode(&points); err != nil {
			t.Error(err)
		}
		elevs := make([]*float64, len(points))
		for i := range points {
			if i == 1 {
				continue
			}
			v := 1000.0 + float64(i)
			elevs[i] = &v
		}
		_ = json.NewEncoder(w).Encode(elevs)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// runCSVCommand runs a CSV command on the test GPX against the given elevation service and
// returns the rows it wrote, keyed by header.
func runCSVCommand(t *testing.T, command, elevationServiceURL string) []map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.gpx")
	if err := os.WriteFile(path, []byte(csvElevationGPX), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_ELEVATION_API_KEY", "")
	t.Setenv("ELEVATION_URL", elevationServiceURL)
	t.Setenv("ELEVATION_TOKEN", "test")
	files = nil
	elevationURL, elevationToken, googleElevationAPIKey = "", "", ""
	wpt2csvTWD97, wpt2csvDist, gpx2csvTWD97 = false, false, false
	rootCmd.SetArgs([]string{command, "--file", path})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	runErr := rootCmd.Execute()
	os.Stdout = saved
	w.Close()
	out := <-done
	if runErr != nil {
		t.Fatalf("%s failed: %v", command, runErr)
	}

	records, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("%s wrote unreadable CSV: %v\n%s", command, err, out)
	}
	if len(records) < 2 {
		t.Fatalf("%s wrote no rows:\n%s", command, out)
	}
	rows := make([]map[string]string, 0, len(records)-1)
	for _, rec := range records[1:] {
		row := map[string]string{}
		for i, h := range records[0] {
			row[h] = rec[i]
		}
		rows = append(rows, row)
	}
	return rows
}

// cell returns a row's value under a header, failing when the command wrote no such column, so
// an empty value always means an empty cell.
func cell(t *testing.T, row map[string]string, header string) string {
	t.Helper()
	v, ok := row[header]
	if !ok {
		t.Fatalf("no column %q", header)
	}
	return v
}

// A waypoint the elevation service has no value for gets an empty calibrated cell; the others
// keep theirs.
func TestWpt2csvLeavesMissingElevationEmpty(t *testing.T) {
	rows := runCSVCommand(t, "wpt2csv", elevationServerWithGap(t))
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	want := []string{"1000.000000", "", "1002.000000"}
	for i, row := range rows {
		if got := cell(t, row, "Elevation (Calibrated) (m)"); got != want[i] {
			t.Errorf("waypoint %d calibrated elevation = %q, want %q", i, got, want[i])
		}
	}
	if got := cell(t, rows[1], "Elevation (m)"); got != "110.000000" {
		t.Errorf("waypoint 1 elevation = %q, want the GPX's own 110", got)
	}
}

// A track point the elevation service has no value for gets empty calibrated cells, and so do
// the calibrated differences of the legs on either side of it; the GPX's own columns stay.
func TestGpx2csvLeavesMissingElevationEmpty(t *testing.T) {
	rows := runCSVCommand(t, "gpx2csv", elevationServerWithGap(t))
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	calibratedLeg := []string{"Gain/Loss (Calibrated) (m)", "Slope (Calibrated)", "Vertical Speed (Calibrated) (m/H)", "KmE/H (Calibrated)", "EpH (Calibrated)"}

	if got := cell(t, rows[0], "Elevation (Calibrated) (m)"); got != "1000.000000" {
		t.Errorf("point 0 calibrated elevation = %q, want 1000", got)
	}
	for i := 1; i <= 2; i++ {
		for _, h := range calibratedLeg {
			if got := cell(t, rows[i], h); got != "" {
				t.Errorf("point %d %s = %q, want empty: a leg end has no elevation", i, h, got)
			}
		}
		if got := cell(t, rows[i], "Gain/Loss (m)"); got != "10.000000" {
			t.Errorf("point %d gain/loss = %q, want the GPX's own 10", i, got)
		}
	}
	if got := cell(t, rows[1], "Elevation (Calibrated) (m)"); got != "" {
		t.Errorf("point 1 calibrated elevation = %q, want empty", got)
	}
	if got := cell(t, rows[2], "Elevation (Calibrated) (m)"); got != "1002.000000" {
		t.Errorf("point 2 calibrated elevation = %q, want 1002", got)
	}
}

// With every elevation known, the calibrated differences are still computed.
func TestGpx2csvComputesCalibratedLegs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var points [][]float64
		_ = json.NewDecoder(r.Body).Decode(&points)
		elevs := make([]float64, len(points))
		for i := range points {
			elevs[i] = 1000 + 20*float64(i)
		}
		_ = json.NewEncoder(w).Encode(elevs)
	}))
	t.Cleanup(srv.Close)
	rows := runCSVCommand(t, "gpx2csv", srv.URL)
	if got := cell(t, rows[1], "Gain/Loss (Calibrated) (m)"); got != "20.000000" {
		t.Errorf("point 1 calibrated gain/loss = %q, want 20", got)
	}
	// 20 m up in one minute.
	if got := cell(t, rows[1], "Vertical Speed (Calibrated) (m/H)"); got != "1200.000000" {
		t.Errorf("point 1 calibrated vertical speed = %q, want 1200", got)
	}
	// The GPX climbs 10 m on this leg and the service 20 m, over the same distance and minute:
	// the calibrated slope is twice the GPX's, and the extra 10 m adds 0.1 km per minute, 6 per
	// hour, to KmE/H and EpH.
	num := func(h string) float64 {
		t.Helper()
		v, err := strconv.ParseFloat(cell(t, rows[1], h), 64)
		if err != nil {
			t.Fatalf("point 1 %s: %v", h, err)
		}
		return v
	}
	if raw, cal := num("Slope"), num("Slope (Calibrated)"); math.Abs(cal-2*raw) > 1e-5 {
		t.Errorf("point 1 calibrated slope %f, want twice the GPX's %f", cal, raw)
	}
	for _, h := range []string{"KmE/H", "EpH"} {
		if raw, cal := num(h), num(h+" (Calibrated)"); math.Abs(cal-raw-6) > 1e-4 {
			t.Errorf("point 1 calibrated %s %f, want the GPX's %f plus 6", h, cal, raw)
		}
	}
	if got := cell(t, rows[2], "Elevation (Calibrated) (m)"); got != "1040.000000" {
		t.Errorf("point 2 calibrated elevation = %q, want 1040", got)
	}
}

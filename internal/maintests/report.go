package maintests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
)

// Result is one test's result in a run of one test file.
type Result string

const (
	ResultPass Result = "pass"
	ResultFail Result = "fail"
	ResultSkip Result = "skip"
)

// MaxReportBytes bounds a report.
const MaxReportBytes = 16 << 20

// ReadReport reads the per-test report commands.test_main wrote to
// NO_MISTAKES_TEST_REPORT: JUnit XML (vitest --reporter=junit, pytest
// --junit-xml, jest-junit, gotestsum) or `go test -json` events. A name
// reported twice keeps its worst result (fail, then pass, then skip). It
// returns false when there is no report or nothing in it names a test, which
// the caller reports as not run, never as a pass.
// ponytail: a test's identity is its reported name; two cases with one name in
// one file (pytest classes) merge.
func ReadReport(file string) (map[string]Result, bool) {
	f, err := os.Open(file)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxReportBytes+1))
	if err != nil || len(data) > MaxReportBytes {
		return nil, false
	}
	data = bytes.TrimSpace(data)
	var results map[string]Result
	switch {
	case len(data) == 0:
		return nil, false
	case data[0] == '<':
		results = readJUnit(data)
	default:
		results = readTestJSON(data)
	}
	return results, len(results) > 0
}

func record(results map[string]Result, name string, r Result) {
	if name == "" {
		return
	}
	prev, ok := results[name]
	switch {
	case !ok, r == ResultFail, r == ResultPass && prev == ResultSkip:
		results[name] = r
	}
}

func readJUnit(data []byte) map[string]Result {
	results := map[string]Result{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return nil // a truncated report names nothing reliably
			}
			return results
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "testcase" {
			continue
		}
		var tc struct {
			Name    string    `xml:"name,attr"`
			Failure *struct{} `xml:"failure"`
			Error   *struct{} `xml:"error"`
			Skipped *struct{} `xml:"skipped"`
		}
		if err := dec.DecodeElement(&tc, &start); err != nil {
			return nil
		}
		switch {
		case tc.Failure != nil || tc.Error != nil:
			record(results, tc.Name, ResultFail)
		case tc.Skipped != nil:
			record(results, tc.Name, ResultSkip)
		default:
			record(results, tc.Name, ResultPass)
		}
	}
}

func readTestJSON(data []byte) map[string]Result {
	results := map[string]Result{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), MaxReportBytes)
	for sc.Scan() {
		var ev struct {
			Action string
			Test   string
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass":
			record(results, ev.Test, ResultPass)
		case "fail":
			record(results, ev.Test, ResultFail)
		case "skip":
			record(results, ev.Test, ResultSkip)
		}
	}
	return results
}

package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

var errSegmentLimit = errors.New("segment exceeds quota or archive limit")

// Keep the original JSON shape. Encode and decode one row at a time to avoid
// holding a second and third copy of an entire uncompressed hour in memory.
type archiveWriter struct {
	out       io.Writer
	remaining int
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		return 0, errSegmentLimit
	}
	w.remaining -= len(p)
	return w.out.Write(p)
}
func encodeArchive(out io.Writer, a storedArchive) error {
	w := &archiveWriter{out, 16 * MiB}
	enc := json.NewEncoder(w)
	write := func(s string) error { _, err := io.WriteString(w, s); return err }
	if err := write(`{"version":2,"entities":`); err != nil {
		return err
	}
	if err := enc.Encode(a.Entities); err != nil {
		return err
	}
	if err := write(`,"frames":[`); err != nil {
		return err
	}
	for i, f := range a.Frames {
		if i > 0 {
			if err := write(","); err != nil {
				return err
			}
		}
		if err := enc.Encode(f); err != nil {
			return err
		}
	}
	if err := write(`],"peaks":{`); err != nil {
		return err
	}
	sep := ""
	for _, f := range a.Frames {
		p := a.Peaks[f.Start]
		if len(p) == 0 {
			continue
		}
		if err := write(sep + `"` + strconv.FormatInt(f.Start, 10) + `":`); err != nil {
			return err
		}
		if err := enc.Encode(p); err != nil {
			return err
		}
		sep = ","
	}
	return write("}}")
}
func decodeArchive(in io.Reader, a *storedArchive) error {
	r := &io.LimitedReader{R: in, N: 16*MiB + 1}
	dec := json.NewDecoder(r)
	invalid := errors.New("invalid archive JSON")
	delim := func(c json.Delim) error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if t != c {
			return invalid
		}
		return nil
	}
	if err := delim('{'); err != nil {
		return err
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return invalid
		}
		seen[name] = true
		switch name {
		case "version":
			err = dec.Decode(&a.Version)
			if err == nil && a.Version > 2 {
				return errUnknownVersion
			}
		case "entities":
			err = dec.Decode(&a.Entities)
		case "frames":
			if err = delim('['); err != nil {
				return err
			}
			for dec.More() {
				var f Frame
				if err = dec.Decode(&f); err != nil {
					return err
				}
				if len(f.Values) > maxEntities+1 || len(a.Frames) >= 86400 {
					return invalid
				}
				a.Frames = append(a.Frames, f)
			}
			err = delim(']')
		case "peaks":
			if err = delim('{'); err != nil {
				return err
			}
			a.Peaks = map[int64][]peakRate{}
			for dec.More() {
				token, e := dec.Token()
				if e != nil {
					return e
				}
				k, ok := token.(string)
				t, e := strconv.ParseInt(k, 10, 64)
				if !ok || e != nil {
					return invalid
				}
				if _, ok = a.Peaks[t]; ok {
					return invalid
				}
				var p []peakRate
				if err = dec.Decode(&p); err != nil {
					return err
				}
				if len(p) > maxEntities+2 {
					return invalid
				}
				a.Peaks[t] = p
			}
			err = delim('}')
		default:
			return invalid
		}
		if err != nil {
			return err
		}
	}
	if err := delim('}'); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF || r.N == 0 {
		return invalid
	}
	return nil
}

// Older readers may reject a new field even before reaching version.
// Probe only on decode failure or before destructive disposal. Do not
// materialize unknown arrays or interpret nested version keys.
func archiveVersion(in io.Reader) (int, error) {
	gz, err := gzip.NewReader(in)
	if err != nil {
		return 0, err
	}
	defer gz.Close()
	dec := json.NewDecoder(io.LimitReader(gz, 16*MiB))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if tok != json.Delim('{') {
		return 0, invalidBackup
	}
	for dec.More() {
		key, e := dec.Token()
		if e != nil {
			return 0, e
		}
		if key == "version" {
			var v int
			if e = dec.Decode(&v); e != nil {
				return 0, e
			}
			if v > 2 {
				return v, errUnknownVersion
			}
			return v, nil
		}
		depth := 0
		for {
			tok, e = dec.Token()
			if e != nil {
				return 0, e
			}
			switch tok {
			case json.Delim('{'), json.Delim('['):
				depth++
			case json.Delim('}'), json.Delim(']'):
				depth--
			}
			if depth == 0 {
				break
			}
		}
	}
	return 0, invalidBackup
}

//go:build ignore

package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	entries, err := os.ReadDir("specs")
	if err != nil {
		fmt.Fprintf(os.Stderr, "packspecs: read specs dir: %v\n", err)
		os.Exit(1)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestCompression)
	})

	for _, name := range names {
		data, err := os.ReadFile(filepath.Join("specs", name))
		if err != nil {
			fmt.Fprintf(os.Stderr, "packspecs: read %s: %v\n", name, err)
			os.Exit(1)
		}
		// Match the LF form stored in Git even when a local edit used CRLF.
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "packspecs: create %s: %v\n", name, err)
			os.Exit(1)
		}
		if _, err := w.Write(data); err != nil {
			fmt.Fprintf(os.Stderr, "packspecs: write %s: %v\n", name, err)
			os.Exit(1)
		}
	}
	if err := zw.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "packspecs: close zip: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile("specs.zip", buf.Bytes(), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "packspecs: write specs.zip: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("packed %d specs into specs.zip (%d bytes)\n", len(names), buf.Len())
}

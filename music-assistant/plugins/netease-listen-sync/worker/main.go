package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// One request and one reply per line over anonymous pipes. Closing stdin
// terminates the worker even when the server is stopped unexpectedly.
func decode(line []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}

func run(input io.Reader, output io.Writer, now func() time.Time) error {
	lines := bufio.NewScanner(input)
	var p policy
	if !lines.Scan() || !decode(lines.Bytes(), &p) || !p.valid() {
		return errors.New("invalid completion settings")
	}
	t := newTracker(p)
	replies := json.NewEncoder(output)
	if err := replies.Encode("ready"); err != nil {
		return err
	}
	for lines.Scan() {
		var e progress
		if !decode(lines.Bytes(), &e) {
			return errors.New("invalid progress report")
		}
		if err := replies.Encode(t.observe(e, now())); err != nil {
			return err
		}
	}
	return lines.Err()
}

func main() {
	if err := run(os.Stdin, os.Stdout, time.Now); err != nil {
		fmt.Fprintln(os.Stderr, "NetEase Listen Sync:", err)
		os.Exit(1)
	}
}

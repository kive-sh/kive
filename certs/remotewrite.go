// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package certs

import (
	"encoding/binary"
	"math"
)

// Remote-write 0.1.0 bodies are a snappy-compressed WriteRequest.
// Only the fields cert metrics send are encoded: timeseries, labels, samples.
// Zero scalars are omitted, matching proto3.

type rwLabel struct {
	Name  string
	Value string
}

type rwSample struct {
	Value     float64
	Timestamp int64
}

type rwTimeSeries struct {
	Labels  []rwLabel
	Samples []rwSample
}

type rwWriteRequest struct {
	Timeseries []rwTimeSeries
}

func marshalWriteRequest(req rwWriteRequest) []byte {
	var buf []byte
	for _, ts := range req.Timeseries {
		buf = appendBytesField(buf, 1, marshalTimeSeries(ts))
	}
	return buf
}

func marshalTimeSeries(ts rwTimeSeries) []byte {
	var buf []byte
	for _, label := range ts.Labels {
		buf = appendBytesField(buf, 1, marshalLabel(label))
	}
	for _, sample := range ts.Samples {
		buf = appendBytesField(buf, 2, marshalSample(sample))
	}
	return buf
}

func marshalLabel(label rwLabel) []byte {
	var buf []byte
	if label.Name != "" {
		buf = appendStringField(buf, 1, label.Name)
	}
	if label.Value != "" {
		buf = appendStringField(buf, 2, label.Value)
	}
	return buf
}

func marshalSample(sample rwSample) []byte {
	var buf []byte
	if sample.Value != 0 {
		buf = appendKey(buf, 1, 1)
		var bits [8]byte
		binary.LittleEndian.PutUint64(bits[:], math.Float64bits(sample.Value))
		buf = append(buf, bits[:]...)
	}
	if sample.Timestamp != 0 {
		buf = appendKey(buf, 2, 0)
		buf = appendVarint(buf, uint64(sample.Timestamp))
	}
	return buf
}

func appendKey(buf []byte, field, wire int) []byte {
	return appendVarint(buf, uint64(field<<3|wire))
}

func appendStringField(buf []byte, field int, value string) []byte {
	return appendBytesField(buf, field, []byte(value))
}

func appendBytesField(buf []byte, field int, value []byte) []byte {
	buf = appendKey(buf, field, 2)
	buf = appendVarint(buf, uint64(len(value)))
	return append(buf, value...)
}

func appendVarint(buf []byte, value uint64) []byte {
	for value >= 0x80 {
		buf = append(buf, byte(value)|0x80)
		value >>= 7
	}
	return append(buf, byte(value))
}

// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package table

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow/go/v15/arrow"
	"github.com/apache/arrow/go/v15/arrow/array"
	"github.com/apache/arrow/go/v15/arrow/memory"
	"github.com/apache/arrow/go/v15/parquet/pqarrow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/charmap"
)

func TestIsTableExtensions(t *testing.T) {
	// Implements: TAB-01
	for _, p := range []string{"a.csv", "b.TSV", "c.tab", "d.xlsx", "e.parquet", "f.jsonl", "g.ndjson"} {
		assert.True(t, IsTable(p), p)
	}
	assert.False(t, IsTable("notes.md"))
	assert.False(t, IsTable("macro.xlsm"))
}

func TestProfileSourceStats(t *testing.T) {
	// Implements: TAB-02
	src, err := NewCSVSource(Reader(strings.NewReader("dept,spend\neng,10\neng,20\nsales,30\nsales,\n"), Format{Delimiter: ','}))
	require.NoError(t, err)
	cols, n, err := ProfileSource(src, 100)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	require.Len(t, cols, 2)
	assert.Equal(t, 2, cols[0].Distinct)
	assert.Equal(t, KindNumber, cols[1].Kind)
	assert.Equal(t, 1, cols[1].Empty)
	assert.Equal(t, 60.0, cols[1].Sum)
	assert.Equal(t, 20.0, cols[1].Mean)
	assert.Equal(t, 3, cols[1].Distinct)
}

func TestJSONLSource(t *testing.T) {
	// Implements: TAB-01
	input := `{"name":"Alice","age":30,"active":true,"meta":{"a":1}}
{"name":"Bob","age":25,"active":false}
`
	src, err := NewJSONLSource(strings.NewReader(input))
	require.NoError(t, err)
	defer func() { _ = src.Close() }()

	page, err := ReadSource(context.Background(), src, Query{Sort: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, page.Total)
	require.Len(t, page.Rows, 2)
	// Columns sorted alphabetically: [active, age, meta, name]. Sorted by col 1 (age) -> Bob (25) first.
	assert.Equal(t, []string{"active", "age", "meta", "name"}, page.Columns)
	assert.Equal(t, "Bob", page.Rows[0].Cells[3])
}

func TestParquetSource(t *testing.T) {
	// Implements: TAB-01
	pool := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "region", Type: arrow.BinaryTypes.String},
		{Name: "qty", Type: arrow.PrimitiveTypes.Int64},
		{Name: "price", Type: arrow.PrimitiveTypes.Float64},
		{Name: "ok", Type: arrow.FixedWidthTypes.Boolean},
		{Name: "day", Type: arrow.FixedWidthTypes.Date32},
	}, nil)

	rb := array.NewRecordBuilder(pool, schema)
	defer rb.Release()

	rb.Field(0).(*array.StringBuilder).AppendValues([]string{"North", "South"}, nil)
	rb.Field(1).(*array.Int64Builder).AppendValues([]int64{10, 25}, nil)
	rb.Field(2).(*array.Float64Builder).AppendValues([]float64{12.5, 99.0}, nil)
	rb.Field(3).(*array.BooleanBuilder).AppendValues([]bool{true, false}, nil)
	d := arrow.Date32FromTime(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	rb.Field(4).(*array.Date32Builder).AppendValues([]arrow.Date32{d, d}, nil)

	rec := rb.NewRecord()
	defer rec.Release()

	var buf bytes.Buffer
	pw, err := pqarrow.NewFileWriter(schema, &buf, nil, pqarrow.DefaultWriterProps())
	require.NoError(t, err)
	require.NoError(t, pw.Write(rec))
	require.NoError(t, pw.Close())

	src, err := NewParquetSource(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	defer func() { _ = src.Close() }()

	assert.Equal(t, []string{"region", "qty", "price", "ok", "day"}, src.Columns())
	r1, err := src.Next()
	require.NoError(t, err)
	assert.Equal(t, []string{"North", "10", "12.5", "true", "2026-05-01"}, r1)
	r2, err := src.Next()
	require.NoError(t, err)
	assert.Equal(t, []string{"South", "25", "99", "false", "2026-05-01"}, r2)
	_, err = src.Next()
	assert.ErrorIs(t, err, io.EOF)
}

func TestApplyCSVEdits(t *testing.T) {
	// Implements: TAB-07
	in := "name\tscore\nAlice\t10\nBob\t20\nCarol\t30\n"
	out, err := ApplyCSVEdits(strings.NewReader(in), Format{Delimiter: '\t'}, []Edit{
		{Op: EditUpdateCell, Row: 1, Col: 1, Value: "15"},
		{Op: EditInsertRow, Row: 2, Values: []string{"Dave", "25"}},
		{Op: EditDeleteRows, Rows: []int{4}},
		{Op: EditAddColumn, Name: "grade"},
		{Op: EditRenameColumn, Col: 0, Name: "student"},
	})
	require.NoError(t, err)
	assert.Contains(t, string(out), "student\tscore\tgrade")
	assert.Contains(t, string(out), "Alice\t15\t")
	assert.Contains(t, string(out), "Dave\t25\t")
	assert.NotContains(t, string(out), "Carol")
}

func TestAggregate(t *testing.T) {
	// Implements: TAB-03
	csvData := "date,region,amount\n2026-01-05,North,10\n2026-01-20,North,30\n2026-02-02,South,50\n2026-02-10,South,10\n"
	src, err := NewCSVSource(Reader(strings.NewReader(csvData), Format{Delimiter: ','}))
	require.NoError(t, err)

	res, err := Aggregate(context.Background(), src, AggregateQuery{
		GroupBy:    []int{0, 1},
		TimeBucket: "month",
		Measures: []AggregateMeasure{
			{Col: 2, Op: "sum"},
			{Col: 2, Op: "avg"},
			{Col: -1, Op: "count"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"date", "region", "sum(amount)", "avg(amount)", "count"}, res.Columns)
	require.Len(t, res.Rows, 2)
	assert.Equal(t, []string{"2026-01", "North", "40", "20", "2"}, res.Rows[0])
	assert.Equal(t, []string{"2026-02", "South", "60", "30", "2"}, res.Rows[1])
}

type badMarshalArray struct {
	arrow.Array
	val any
}

func (b badMarshalArray) IsNull(int) bool          { return false }
func (b badMarshalArray) GetOneForMarshal(int) any { return b.val }

type funcRowSource struct {
	cols []string
	next func() ([]string, error)
}

func (f *funcRowSource) Columns() []string       { return f.cols }
func (f *funcRowSource) Next() ([]string, error) { return f.next() }
func (f *funcRowSource) Close() error            { return nil }

type errAfterReader struct {
	prefix []byte
	pos    int
	err    error
}

func (e *errAfterReader) Read(p []byte) (int, error) {
	if e.pos < len(e.prefix) {
		n := copy(p, e.prefix[e.pos:])
		e.pos += n
		return n, nil
	}
	return 0, e.err
}

func TestAggregate_ValidationAndErrors(t *testing.T) {
	csvData := "date,region,amount\n2026-01-05,North,10\n"
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name    string
		ctx     context.Context
		q       AggregateQuery
		wantErr string
	}{
		{
			name:    "canceled context",
			ctx:     canceledCtx,
			q:       AggregateQuery{},
			wantErr: context.Canceled.Error(),
		},
		{
			name:    "too many group_by columns",
			ctx:     context.Background(),
			q:       AggregateQuery{GroupBy: []int{0, 1, 2}},
			wantErr: "at most 2 group_by columns",
		},
		{
			name:    "negative group_by column",
			ctx:     context.Background(),
			q:       AggregateQuery{GroupBy: []int{-1}},
			wantErr: "out of range",
		},
		{
			name:    "group_by column out of range",
			ctx:     context.Background(),
			q:       AggregateQuery{GroupBy: []int{5}},
			wantErr: "out of range",
		},
		{
			name:    "unsupported measure op",
			ctx:     context.Background(),
			q:       AggregateQuery{Measures: []AggregateMeasure{{Col: 2, Op: "median"}}},
			wantErr: "unsupported measure op",
		},
		{
			name:    "measure column out of range",
			ctx:     context.Background(),
			q:       AggregateQuery{Measures: []AggregateMeasure{{Col: 9, Op: "sum"}}},
			wantErr: "measure column 9 out of range",
		},
		{
			name:    "bad filter expression",
			ctx:     context.Background(),
			q:       AggregateQuery{Filters: map[int]string{2: ">notanumber"}},
			wantErr: ErrBadFilter.Error(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, err := NewCSVSource(Reader(strings.NewReader(csvData), Format{Delimiter: ','}))
			require.NoError(t, err)
			_, err = Aggregate(tc.ctx, src, tc.q)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestAggregate_MeasuresSortingBucketsAndLimits(t *testing.T) {
	t.Run("default measure and filters and search and empty group", func(t *testing.T) {
		rows := [][]string{
			{"North", "10"},
			{"North", "20"},
			{"", "5"},
			{"South", "99"}, // filtered out by amount <= 50
			{"West"},        // short row
		}
		idx := 0
		src := &funcRowSource{
			cols: []string{"region", "amount"},
			next: func() ([]string, error) {
				if idx >= len(rows) {
					return nil, io.EOF
				}
				r := rows[idx]
				idx++
				return r, nil
			},
		}
		res, err := Aggregate(context.Background(), src, AggregateQuery{
			GroupBy: []int{0},
			Filters: map[int]string{1: "<=50"},
			Limit:   maxAggLimit + 50,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"region", "count"}, res.Columns)
		assert.Equal(t, 5, res.Total)
		assert.Equal(t, 3, res.Matched)
		require.Len(t, res.Rows, 2)
		assert.Equal(t, []string{"North", "2"}, res.Rows[0])
		assert.Equal(t, []string{"(empty)", "1"}, res.Rows[1])
	})

	t.Run("measures min max avg sum count with zero numeric values and limit truncation", func(t *testing.T) {
		rows := [][]string{
			{"A", "10"},
			{"A", "30"},
			{"B", "notnum"},
			{"C"}, // short row, missing measure col
		}
		for _, op := range []string{"min", "max", "avg", "sum", "count"} {
			t.Run("sort by "+op, func(t *testing.T) {
				idx := 0
				src := &funcRowSource{
					cols: []string{"grp", "val"},
					next: func() ([]string, error) {
						if idx >= len(rows) {
							return nil, io.EOF
						}
						r := rows[idx]
						idx++
						return r, nil
					},
				}
				res, err := Aggregate(context.Background(), src, AggregateQuery{
					GroupBy: []int{0},
					Measures: []AggregateMeasure{
						{Col: 1, Op: op},
						{Col: 1, Op: "min"},
						{Col: 1, Op: "max"},
						{Col: 1, Op: "avg"},
						{Col: 1, Op: "sum"},
					},
					Limit: 2,
				})
				require.NoError(t, err)
				assert.True(t, res.Truncated)
				require.Len(t, res.Rows, 2)
				// Group A has numeric values 10 and 30.
				assert.Equal(t, "A", res.Rows[0][0])
				assert.Equal(t, "10", res.Rows[0][2])
				assert.Equal(t, "30", res.Rows[0][3])
				assert.Equal(t, "20", res.Rows[0][4])
				assert.Equal(t, "40", res.Rows[0][5])
				// Second row (B or C) has no numeric values -> empty formatted measures.
				assert.Equal(t, "", res.Rows[1][2])
			})
		}
		// Unknown op fallback in measureNumeric.
		assert.Equal(t, 0.0, measureNumeric(&aggState{}, 0, AggregateMeasure{Op: "unknown"}))
	})

	t.Run("time buckets year month week day and unparseable", func(t *testing.T) {
		cases := []struct {
			name   string
			bucket string
			raw    string
			want   string
		}{
			{"year", "year", "2026-03-15", "2026"},
			{"month", "month", "2026-03-15", "2026-03"},
			{"week", "week", "2026-01-05", "2026-W02"},
			{"day", "day", "2026-03-15T12:30:00Z", "2026-03-15"},
			{"unparseable", "day", "not-a-date", "not-a-date"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, bucketTime(tc.raw, tc.bucket))
			})
		}
	})

	t.Run("context canceled mid-stream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		src := &funcRowSource{
			cols: []string{"k"},
			next: func() ([]string, error) {
				n++
				if n == 4096 {
					cancel()
				}
				return []string{"g"}, nil
			},
		}
		_, err := Aggregate(ctx, src, AggregateQuery{GroupBy: []int{0}})
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("source error propagated", func(t *testing.T) {
		boom := errors.New("boom")
		src := &funcRowSource{
			cols: []string{"k"},
			next: func() ([]string, error) { return nil, boom },
		}
		_, err := Aggregate(context.Background(), src, AggregateQuery{GroupBy: []int{0}})
		assert.ErrorIs(t, err, boom)
	})

	t.Run("maxTrackedGroups truncation", func(t *testing.T) {
		i := 0
		src := &funcRowSource{
			cols: []string{"k"},
			next: func() ([]string, error) {
				if i >= maxTrackedGroups+5 {
					return nil, io.EOF
				}
				k := fmt.Sprintf("g-%d", i)
				i++
				return []string{k}, nil
			},
		}
		res, err := Aggregate(context.Background(), src, AggregateQuery{
			GroupBy: []int{0},
			Limit:   10,
		})
		require.NoError(t, err)
		assert.True(t, res.Truncated)
		assert.Equal(t, maxTrackedGroups+5, res.Total)
		assert.Len(t, res.Rows, 10)
	})
}

func TestApplyCSVEdits_EdgeCasesAndErrors(t *testing.T) {
	t.Run("empty input fails header read", func(t *testing.T) {
		_, err := ApplyCSVEdits(strings.NewReader(""), Format{Delimiter: ','}, nil)
		assert.Error(t, err)
	})

	t.Run("reader IO error during rows", func(t *testing.T) {
		boom := errors.New("disk failure")
		r := &errAfterReader{prefix: []byte("a,b\n1,2\n"), err: boom}
		_, err := ApplyCSVEdits(r, Format{Delimiter: ','}, nil)
		assert.ErrorIs(t, err, boom)
	})

	t.Run("extend short row, append row, delete noop and dupes, latin1 output", func(t *testing.T) {
		latin1In, err := charmap.Windows1252.NewEncoder().String("name;city\nAlice\nBob;Café\n")
		require.NoError(t, err)
		out, err := ApplyCSVEdits(strings.NewReader(latin1In), Format{Delimiter: ';', Latin1: true}, []Edit{
			{Op: EditUpdateCell, Row: 1, Col: 2, Value: "extra"},
			{Op: EditInsertRow, Row: 0, Values: []string{"Carol", "Paris"}},
			{Op: EditDeleteRows, Rows: nil},
			{Op: EditDeleteRows, Rows: []int{0, 99, 2, 2}},
		})
		require.NoError(t, err)
		decoded := Decode(out, Format{Latin1: true})
		assert.Contains(t, decoded, "name;city\n")
		assert.Contains(t, decoded, "Alice;;extra\n")
		assert.Contains(t, decoded, "Carol;Paris\n")
		assert.NotContains(t, decoded, "Bob")
	})

	errorCases := []struct {
		name string
		edit Edit
	}{
		{"update row 0", Edit{Op: EditUpdateCell, Row: 0, Col: 0, Value: "x"}},
		{"update row out of range", Edit{Op: EditUpdateCell, Row: 5, Col: 0, Value: "x"}},
		{"update negative col", Edit{Op: EditUpdateCell, Row: 1, Col: -1, Value: "x"}},
		{"add column empty name", Edit{Op: EditAddColumn, Name: ""}},
		{"rename negative col", Edit{Op: EditRenameColumn, Col: -1, Name: "x"}},
		{"rename col out of range", Edit{Op: EditRenameColumn, Col: 9, Name: "x"}},
		{"rename empty name", Edit{Op: EditRenameColumn, Col: 0, Name: ""}},
		{"unknown op", Edit{Op: "bogus"}},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ApplyCSVEdits(strings.NewReader("a,b\n1,2\n"), Format{Delimiter: ','}, []Edit{tc.edit})
			assert.Error(t, err)
		})
	}

	t.Run("latin1 encode errors on header, row, and flush", func(t *testing.T) {
		pad := strings.Repeat("x", 5000)
		// Unencodable rune in a >4KB header forces bufio flush during cw.Write(header).
		_, err := ApplyCSVEdits(strings.NewReader("a\n1\n"), Format{Delimiter: ',', Latin1: true}, []Edit{
			{Op: EditRenameColumn, Col: 0, Name: pad + "😀"},
		})
		assert.Error(t, err)

		// Unencodable rune in a >4KB data row forces bufio flush during cw.Write(row).
		_, err = ApplyCSVEdits(strings.NewReader("a\n1\n"), Format{Delimiter: ',', Latin1: true}, []Edit{
			{Op: EditUpdateCell, Row: 1, Col: 0, Value: pad + "😀"},
		})
		assert.Error(t, err)

		// Unencodable rune in a short cell triggers error on cw.Flush().
		_, err = ApplyCSVEdits(strings.NewReader("a\n1\n"), Format{Delimiter: ',', Latin1: true}, []Edit{
			{Op: EditUpdateCell, Row: 1, Col: 0, Value: "😀"},
		})
		assert.Error(t, err)
	})
}

func TestJSONLSource_EdgeCasesAndStreaming(t *testing.T) {
	t.Run("empty or invalid only returns EOF", func(t *testing.T) {
		_, err := NewJSONLSource(strings.NewReader("\n   \nnot-json\n"))
		assert.ErrorIs(t, err, io.EOF)
	})

	t.Run("scanner error during sampling", func(t *testing.T) {
		boom := errors.New("read failed")
		_, err := NewJSONLSource(&errAfterReader{prefix: []byte("{\"a\":1}\n"), err: boom})
		assert.ErrorIs(t, err, boom)
	})

	t.Run("null, blank, invalid, streaming past sample limit, unknown keys", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("\n")
		b.WriteString("{bad json}\n")
		b.WriteString("{\"a\":null,\"b\":1}\n")
		for i := 1; i < jsonlSampleLimit; i++ {
			fmt.Fprintf(&b, "{\"a\":\"v%d\",\"b\":%d}\n", i, i)
		}
		// Lines beyond jsonlSampleLimit exercise the streaming loop in Next().
		b.WriteString("\n")
		b.WriteString("{corrupt}\n")
		b.WriteString("{\"a\":\"streamed\",\"b\":999,\"unseen\":\"ignored\"}\n")

		src, err := NewJSONLSource(strings.NewReader(b.String()))
		require.NoError(t, err)
		defer func() { _ = src.Close() }()

		assert.Equal(t, []string{"a", "b"}, src.Columns())

		first, err := src.Next()
		require.NoError(t, err)
		assert.Equal(t, []string{"", "1"}, first)

		var last []string
		count := 1
		for {
			row, err := src.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			last = row
			count++
		}
		assert.Equal(t, jsonlSampleLimit+1, count)
		assert.Equal(t, []string{"streamed", "999"}, last)
	})

	t.Run("scanner error during streaming", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < jsonlSampleLimit; i++ {
			fmt.Fprintf(&b, "{\"a\":%d}\n", i)
		}
		boom := errors.New("stream fail")
		src, err := NewJSONLSource(&errAfterReader{prefix: []byte(b.String()), err: boom})
		require.NoError(t, err)
		for i := 0; i < jsonlSampleLimit; i++ {
			_, err := src.Next()
			require.NoError(t, err)
		}
		_, err = src.Next()
		assert.ErrorIs(t, err, boom)
	})

	t.Run("formatJSONValue unmarshalable fallback", func(t *testing.T) {
		got := formatJSONValue(make(chan int))
		assert.NotEmpty(t, got)
	})
}

func TestParquetSource_AllTypesAndErrors(t *testing.T) {
	t.Run("invalid parquet bytes", func(t *testing.T) {
		_, err := NewParquetSource(bytes.NewReader([]byte("not parquet")), 11)
		assert.Error(t, err)
	})

	t.Run("close zero value ParquetSource", func(t *testing.T) {
		var s ParquetSource
		assert.NoError(t, s.Close())
	})

	t.Run("all arrow types, nulls, nested types, early close, and multi-batch", func(t *testing.T) {
		pool := memory.NewGoAllocator()
		schema := arrow.NewSchema([]arrow.Field{
			{Name: "str", Type: arrow.BinaryTypes.String, Nullable: true},
			{Name: "lstr", Type: arrow.BinaryTypes.LargeString, Nullable: true},
			{Name: "b", Type: arrow.FixedWidthTypes.Boolean, Nullable: true},
			{Name: "i8", Type: arrow.PrimitiveTypes.Int8, Nullable: true},
			{Name: "i16", Type: arrow.PrimitiveTypes.Int16, Nullable: true},
			{Name: "i32", Type: arrow.PrimitiveTypes.Int32, Nullable: true},
			{Name: "i64", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
			{Name: "u8", Type: arrow.PrimitiveTypes.Uint8, Nullable: true},
			{Name: "u16", Type: arrow.PrimitiveTypes.Uint16, Nullable: true},
			{Name: "u32", Type: arrow.PrimitiveTypes.Uint32, Nullable: true},
			{Name: "u64", Type: arrow.PrimitiveTypes.Uint64, Nullable: true},
			{Name: "f32", Type: arrow.PrimitiveTypes.Float32, Nullable: true},
			{Name: "f64", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
			{Name: "d32", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
			{Name: "d64", Type: arrow.FixedWidthTypes.Date64, Nullable: true},
			{Name: "ts", Type: arrow.FixedWidthTypes.Timestamp_us, Nullable: true},
			{Name: "bin", Type: arrow.BinaryTypes.Binary, Nullable: true},
			{Name: "list", Type: arrow.ListOf(arrow.PrimitiveTypes.Int32), Nullable: true},
		}, nil)

		rb := array.NewRecordBuilder(pool, schema)
		defer rb.Release()

		ts := time.Date(2026, 5, 1, 14, 30, 0, 0, time.UTC)
		d32 := arrow.Date32FromTime(ts)
		d64 := arrow.Date64FromTime(ts)
		tsVal, err := arrow.TimestampFromTime(ts, arrow.Microsecond)
		require.NoError(t, err)

		// Row 0: populated values.
		rb.Field(0).(*array.StringBuilder).Append("hello")
		rb.Field(1).(*array.LargeStringBuilder).Append("large")
		rb.Field(2).(*array.BooleanBuilder).Append(true)
		rb.Field(3).(*array.Int8Builder).Append(-8)
		rb.Field(4).(*array.Int16Builder).Append(-16)
		rb.Field(5).(*array.Int32Builder).Append(-32)
		rb.Field(6).(*array.Int64Builder).Append(-64)
		rb.Field(7).(*array.Uint8Builder).Append(8)
		rb.Field(8).(*array.Uint16Builder).Append(16)
		rb.Field(9).(*array.Uint32Builder).Append(32)
		rb.Field(10).(*array.Uint64Builder).Append(64)
		rb.Field(11).(*array.Float32Builder).Append(1.5)
		rb.Field(12).(*array.Float64Builder).Append(2.5)
		rb.Field(13).(*array.Date32Builder).Append(d32)
		rb.Field(14).(*array.Date64Builder).Append(d64)
		rb.Field(15).(*array.TimestampBuilder).Append(tsVal)
		rb.Field(16).(*array.BinaryBuilder).Append([]byte("abc"))
		lb := rb.Field(17).(*array.ListBuilder)
		lb.Append(true)
		lb.ValueBuilder().(*array.Int32Builder).AppendValues([]int32{1, 2}, nil)

		// Row 1: all nulls.
		for i := 0; i < schema.NumFields(); i++ {
			rb.Field(i).AppendNull()
		}

		rec := rb.NewRecord()
		defer rec.Release()

		var buf bytes.Buffer
		pw, err := pqarrow.NewFileWriter(schema, &buf, nil, pqarrow.DefaultWriterProps())
		require.NoError(t, err)
		require.NoError(t, pw.Write(rec))
		require.NoError(t, pw.Close())

		src, err := NewParquetSource(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		r0, err := src.Next()
		require.NoError(t, err)
		assert.Equal(t, []string{
			"hello", "large", "true",
			"-8", "-16", "-32", "-64",
			"8", "16", "32", "64",
			"1.5", "2.5",
			"2026-05-01", "2026-05-01T00:00:00Z", "2026-05-01T14:30:00Z",
			"YWJj", "[1,2]",
		}, r0)
		// Close while curRec is still held (row 1 unread).
		require.NoError(t, src.Close())

		// Reopen and read all rows including nulls and EOF.
		src2, err := NewParquetSource(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		defer func() { _ = src2.Close() }()
		_, err = src2.Next()
		require.NoError(t, err)
		r1, err := src2.Next()
		require.NoError(t, err)
		for _, cell := range r1 {
			assert.Empty(t, cell)
		}
		_, err = src2.Next()
		assert.ErrorIs(t, err, io.EOF)
	})

	t.Run("multi-batch parquet and formatArrowValue fallbacks", func(t *testing.T) {
		pool := memory.NewGoAllocator()
		// Nil array returns "".
		assert.Equal(t, "", formatArrowValue(nil, 0))

		// Direct formatArrowValue for LargeString, Date64, and unmarshalable NaN list.
		lsb := array.NewLargeStringBuilder(pool)
		lsb.Append("big")
		lsArr := lsb.NewArray()
		assert.Equal(t, "big", formatArrowValue(lsArr, 0))
		lsArr.Release()
		lsb.Release()

		d64b := array.NewDate64Builder(pool)
		d64b.Append(arrow.Date64FromTime(time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)))
		d64Arr := d64b.NewArray()
		assert.Equal(t, "2026-06-15", formatArrowValue(d64Arr, 0))
		d64Arr.Release()
		d64b.Release()

		assert.Equal(t, "NaN", formatArrowValue(badMarshalArray{val: math.NaN()}, 0))

		// Multi-batch (>1024 rows) to exercise releasing curRec between batches.
		schema := arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int32}}, nil)
		rb := array.NewRecordBuilder(pool, schema)
		defer rb.Release()
		ib := rb.Field(0).(*array.Int32Builder)
		for i := int32(0); i < 1030; i++ {
			ib.Append(i)
		}
		rec := rb.NewRecord()
		defer rec.Release()

		var buf bytes.Buffer
		pw, err := pqarrow.NewFileWriter(schema, &buf, nil, pqarrow.DefaultWriterProps())
		require.NoError(t, err)
		require.NoError(t, pw.Write(rec))
		require.NoError(t, pw.Close())

		src, err := NewParquetSource(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		defer func() { _ = src.Close() }()
		count := 0
		for {
			_, err := src.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			count++
		}
		assert.Equal(t, 1030, count)
	})
}

func TestQueryAndTable_RemainingBranches(t *testing.T) {
	// Unknown filter op returns false.
	assert.False(t, Filter{op: "bogus"}.Match("5"))

	// CSVSource.Close is a no-op.
	csvSrc, err := NewCSVSource(Reader(strings.NewReader("a,b\n1,2\n"), Format{Delimiter: ','}))
	require.NoError(t, err)
	assert.NoError(t, csvSrc.Close())

	// ReadSource with canceled context before reading.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ReadSource(canceledCtx, csvSrc, Query{Sort: -1})
	assert.ErrorIs(t, err, context.Canceled)

	// ReadSource with Export: true and jagged short row in sortRows.
	jaggedRows := [][]string{{"a"}, {"b", "2"}, {"c", "1"}}
	idx := 0
	jaggedSrc := &funcRowSource{
		cols: []string{"k", "v"},
		next: func() ([]string, error) {
			if idx >= len(jaggedRows) {
				return nil, io.EOF
			}
			r := jaggedRows[idx]
			idx++
			return r, nil
		},
	}
	page, err := ReadSource(context.Background(), jaggedSrc, Query{Sort: 1, Export: true})
	require.NoError(t, err)
	require.Len(t, page.Rows, 3)
	assert.Equal(t, "c", page.Rows[0].Cells[0])
	assert.Equal(t, "a", page.Rows[2].Cells[0]) // missing col sorts last

	// ReadSource canceled mid-stream at row 4096.
	ctx2, cancel2 := context.WithCancel(context.Background())
	n := 0
	cancelSrc := &funcRowSource{
		cols: []string{"k"},
		next: func() ([]string, error) {
			n++
			if n == 4096 {
				cancel2()
			}
			return []string{"x"}, nil
		},
	}
	_, err = ReadSource(ctx2, cancelSrc, Query{Sort: -1})
	assert.ErrorIs(t, err, context.Canceled)

	// ReadSource and ProfileSource propagate source errors.
	boom := errors.New("source boom")
	errSrc := &funcRowSource{
		cols: []string{"k"},
		next: func() ([]string, error) { return nil, boom },
	}
	_, err = ReadSource(context.Background(), errSrc, Query{Sort: -1})
	assert.ErrorIs(t, err, boom)
	_, _, err = ProfileSource(errSrc, 10)
	assert.ErrorIs(t, err, boom)

	// EditFormatCells on CSV fails cleanly.
	_, err = ApplyCSVEdits(strings.NewReader("a,b\n1,2\n"), Format{Delimiter: ','}, []Edit{{Op: EditFormatCells, Row: 1, Col: 0, Value: "{}"}})
	assert.Error(t, err)

	// FormatSource and FormulaSource propagate through ReadSource.
	richSrc := &richRowSource{
		cols:     []string{"a", "b"},
		rows:     [][]string{{"10", "20"}},
		formulas: [][]string{{"", "=A2*2"}},
		formats:  [][]string{{`{"bold":true}`, ""}},
	}
	richPage, err := ReadSource(context.Background(), richSrc, Query{Sort: -1})
	require.NoError(t, err)
	require.Len(t, richPage.Rows, 1)
	assert.Equal(t, []string{"", "=A2*2"}, richPage.Rows[0].Formulas)
	assert.Equal(t, []string{`{"bold":true}`, ""}, richPage.Rows[0].Formats)
}

type richRowSource struct {
	cols     []string
	rows     [][]string
	formulas [][]string
	formats  [][]string
	idx      int
}

func (r *richRowSource) Columns() []string { return r.cols }
func (r *richRowSource) Close() error      { return nil }
func (r *richRowSource) Next() ([]string, error) {
	if r.idx >= len(r.rows) {
		return nil, io.EOF
	}
	out := r.rows[r.idx]
	r.idx++
	return out, nil
}
func (r *richRowSource) RowFormulas() []string {
	if r.idx == 0 || r.idx > len(r.formulas) {
		return nil
	}
	return r.formulas[r.idx-1]
}
func (r *richRowSource) RowFormats() []string {
	if r.idx == 0 || r.idx > len(r.formats) {
		return nil
	}
	return r.formats[r.idx-1]
}

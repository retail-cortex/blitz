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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/apache/arrow/go/v15/arrow"
	"github.com/apache/arrow/go/v15/arrow/array"
	"github.com/apache/arrow/go/v15/arrow/memory"
	"github.com/apache/arrow/go/v15/parquet/file"
	"github.com/apache/arrow/go/v15/parquet/pqarrow"
)

// ParquetSource streams rows from an Apache Parquet file via Arrow RecordReader
// without loading the entire dataset into memory (TAB-01).
type ParquetSource struct {
	pf     *file.Reader
	rr     pqarrow.RecordReader
	cols   []string
	curRec arrow.Record
	recRow int64
}

// NewParquetSource opens a Parquet file from r (of byte length size) and
// prepares a streaming RowSource.
func NewParquetSource(r io.ReaderAt, size int64) (*ParquetSource, error) {
	sr := io.NewSectionReader(r, 0, size)
	pf, err := file.NewParquetReader(sr)
	if err != nil {
		return nil, fmt.Errorf("open parquet: %w", err)
	}
	fr, err := pqarrow.NewFileReader(pf, pqarrow.ArrowReadProperties{BatchSize: 1024}, memory.DefaultAllocator)
	if err != nil {
		_ = pf.Close()
		return nil, fmt.Errorf("parquet arrow reader: %w", err)
	}
	schema, err := fr.Schema()
	if err != nil {
		_ = pf.Close()
		return nil, fmt.Errorf("parquet schema: %w", err)
	}
	cols := make([]string, schema.NumFields())
	for i := 0; i < schema.NumFields(); i++ {
		cols[i] = schema.Field(i).Name
	}
	rr, err := fr.GetRecordReader(context.Background(), nil, nil)
	if err != nil {
		_ = pf.Close()
		return nil, fmt.Errorf("parquet record reader: %w", err)
	}
	return &ParquetSource{
		pf:   pf,
		rr:   rr,
		cols: cols,
	}, nil
}

// Columns returns the Parquet schema's top-level field names.
func (s *ParquetSource) Columns() []string { return s.cols }

// Next returns the next row from the current Arrow record batch, advancing
// batches as needed, or io.EOF when finished.
func (s *ParquetSource) Next() ([]string, error) {
	for s.curRec == nil || s.recRow >= s.curRec.NumRows() {
		if s.curRec != nil {
			s.curRec.Release()
			s.curRec = nil
		}
		if !s.rr.Next() {
			if err := s.rr.Err(); err != nil {
				return nil, err
			}
			return nil, io.EOF
		}
		s.curRec = s.rr.Record()
		s.curRec.Retain()
		s.recRow = 0
	}

	rowIdx := int(s.recRow)
	s.recRow++
	nCols := int(s.curRec.NumCols())
	row := make([]string, nCols)
	for c := 0; c < nCols; c++ {
		row[c] = formatArrowValue(s.curRec.Column(c), rowIdx)
	}
	return row, nil
}

// Close releases the current Arrow record, record reader, and Parquet reader.
func (s *ParquetSource) Close() error {
	if s.curRec != nil {
		s.curRec.Release()
		s.curRec = nil
	}
	if s.rr != nil {
		s.rr.Release()
	}
	if s.pf != nil {
		return s.pf.Close()
	}
	return nil
}

func formatArrowValue(col arrow.Array, row int) string {
	if col == nil || col.IsNull(row) {
		return ""
	}
	switch a := col.(type) {
	case *array.String:
		return a.Value(row)
	case *array.LargeString:
		return a.Value(row)
	case *array.Boolean:
		if a.Value(row) {
			return "true"
		}
		return "false"
	case *array.Int8:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Int16:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Int32:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Int64:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Uint8:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Uint16:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Uint32:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Uint64:
		return fmt.Sprintf("%d", a.Value(row))
	case *array.Float32:
		return fmt.Sprintf("%g", a.Value(row))
	case *array.Float64:
		return fmt.Sprintf("%g", a.Value(row))
	case *array.Date32:
		return a.Value(row).ToTime().UTC().Format(time.DateOnly)
	case *array.Date64:
		return a.Value(row).ToTime().UTC().Format(time.DateOnly)
	case *array.Timestamp:
		dt := a.DataType().(*arrow.TimestampType)
		t := a.Value(row).ToTime(dt.Unit).UTC()
		return t.Format(time.RFC3339)
	default:
		// Nested types (List, Struct, Map, Decimal) fall back cleanly.
		if b, err := json.Marshal(a.GetOneForMarshal(row)); err == nil {
			s := string(b)
			if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
				var unq string
				if json.Unmarshal(b, &unq) == nil {
					return unq
				}
			}
			return s
		}
		return fmt.Sprint(a.GetOneForMarshal(row))
	}
}

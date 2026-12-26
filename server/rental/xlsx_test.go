package rental

import (
	"archive/zip"
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestWriteXLSXMonthCellIsText(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	rows := [][]string{{"房号", "租户名", "月份"}, {"101", "张三", "2026-11"}}
	writeXLSX(c, "test.xlsx", rows)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != xlsxMimeType {
		t.Fatalf("content-type = %q, want %q", got, xlsxMimeType)
	}
	zr, err := zip.NewReader(bytes.NewReader(recorder.Body.Bytes()), int64(recorder.Body.Len()))
	if err != nil {
		t.Fatalf("open xlsx zip: %v", err)
	}
	var sheet string
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r)
			_ = r.Close()
			sheet = buf.String()
			break
		}
	}
	if sheet == "" {
		t.Fatal("sheet1.xml missing")
	}
	if !strings.Contains(sheet, `<c r="C2" t="inlineStr" s="1">`) {
		t.Fatalf("month cell is not explicit inline text: %s", sheet)
	}
	if !strings.Contains(sheet, `<t xml:space="preserve">2026-11</t>`) {
		t.Fatalf("month value missing: %s", sheet)
	}
	// 所有单元格（不只是第 3 列）都必须是文本样式，否则抄表导出的账期在第 1 列、
	// 抄表时间在第 2 列仍会被 WPS/Excel 自动转成 Dec-26、2026/12/26。
	if got, want := strings.Count(sheet, `<c `), len(rows[0])+len(rows[1]); got != want {
		t.Fatalf("cell count = %d, want %d: %s", got, want, sheet)
	}
	if got := strings.Count(sheet, `t="inlineStr" s="1"`); got != strings.Count(sheet, `<c `) {
		t.Fatalf("not all cells use text style: %s", sheet)
	}
}

// TestMeterExportXLSXKeepsDateText 抄表记录导出（xlsx）账期/抄表时间/租约到期原样保持
// YYYY-MM / YYYY-MM-DD，单元格都是文本格式，WPS/Excel 不会再自动改格式；文件名时间戳
// 统一为 YYYY-MM-DD_HH-mm-ss。
func TestMeterExportXLSXKeepsDateText(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "XLSX-METER", 800, 0, 0)
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).Update("lease_end_date", "2027-08-31").Error; err != nil {
		t.Fatalf("set lease end: %v", err)
	}
	rec := seedMeterP1Record(t, env, env.personalLedger, room.ID, "2026-12", "2026-12-26", 12.5, 88.8, 0)
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/meter-records/export?ids=%d&format=xlsx", rec.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("meter export = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != xlsxMimeType {
		t.Fatalf("content-type = %q, want %q", ct, xlsxMimeType)
	}
	cd := w.Header().Get("Content-Disposition")
	if !regexp.MustCompile(`_\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.xlsx`).MatchString(cd) {
		t.Fatalf("content-disposition = %q, want xlsx with YYYY-MM-DD_HH-mm-ss stamp", cd)
	}
	records, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("read exported xlsx: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("exported rows = %d", len(records))
	}
	idx := map[string]int{}
	for i, h := range records[0] {
		idx[h] = i
	}
	for _, col := range []string{"账期", "抄表时间", "租约到期"} {
		if _, ok := idx[col]; !ok {
			t.Fatalf("missing column %q in %v", col, records[0])
		}
	}
	var row []string
	for _, r := range records[1:] {
		if idx["房号"] < len(r) && r[idx["房号"]] == "XLSX-METER" {
			row = r
			break
		}
	}
	if row == nil {
		t.Fatalf("exported meter row not found: %v", records)
	}
	if got := row[idx["账期"]]; got != "2026-12" {
		t.Fatalf("账期 = %q, want 2026-12", got)
	}
	if got := row[idx["抄表时间"]]; got != "2026-12-26" {
		t.Fatalf("抄表时间 = %q, want 2026-12-26", got)
	}
	if got := row[idx["租约到期"]]; got != "2027-08-31" {
		t.Fatalf("租约到期 = %q, want 2027-08-31", got)
	}
	// 解包查看 sheet XML：确认全列 text 样式，不是靠表格软件碰巧显示。
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("open xlsx zip: %v", err)
	}
	var sheet string
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r)
			_ = r.Close()
			sheet = buf.String()
			break
		}
	}
	if sheet == "" || strings.Count(sheet, `t="inlineStr" s="1"`) != strings.Count(sheet, `<c `) {
		t.Fatalf("meter export sheet not all text cells: %s", sheet)
	}
}

func TestReadXLSXSharedStringsAndSparseCells(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := map[string]string{
		"xl/sharedStrings.xml":     `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>房号</t></si><si><t>2026-11</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row></sheetData></worksheet>`,
	}
	for name, content := range parts {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(content))
	}
	_ = zw.Close()
	records, err := readXLSXRecords(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || len(records[0]) != 3 || records[0][0] != "房号" || records[0][1] != "" || records[0][2] != "2026-11" {
		t.Fatalf("records = %#v", records)
	}
}

func TestBillsExportXLSXUsesYYYYMMText(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "XLSX-EXP", 300, 10, 0)
	createBillFor(t, env, room.ID, "2026-11")
	w := env.do(http.MethodGet, "/api/rental/export?format=xlsx", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export = %d %s", w.Code, w.Body.String())
	}
	records, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("read exported xlsx: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("exported rows = %d", len(records))
	}
	monthRE := regexp.MustCompile(`^\d{4}-\d{2}$`)
	for _, row := range records[1:] {
		if len(row) > 2 && row[0] == "XLSX-EXP" {
			if row[2] != "2026-11" || !monthRE.MatchString(row[2]) {
				t.Fatalf("month = %q, want 2026-11 text", row[2])
			}
			return
		}
	}
	t.Fatal("exported room not found")
}

func TestImportXLSXRoundTrip(t *testing.T) {
	env := setupEnv(t)
	env.seedRoom("XLSX-IMP", 300, 0)
	rows := [][]string{
		billColumns,
		{"XLSX-IMP", "导入租户", "2026-11", "300", "0", "0", "0", "0", "0", "0", "0", "0", "0", "10", "0", "0", "", "按吨", "月付"},
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writeXLSX(c, "import.xlsx", rows)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "import.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(recorder.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/rental/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+env.token)
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("import xlsx = %d %s", w.Code, w.Body.String())
	}
	bill := env.fetchBill("2026-11", "XLSX-IMP")
	if num(bill["total_amount"]) != 310 {
		t.Fatalf("total = %v, want 310", bill["total_amount"])
	}
}

func TestReadXLSXRejectsOversizedColumn(t *testing.T) {
	sheet := `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="XFE1" t="inlineStr"><is><t>x</t></is></c></row></sheetData></worksheet>`
	raw := makeXLSXTestArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sheet})
	if _, err := readXLSXRecords(bytes.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "列数超过限制") {
		t.Fatalf("oversized column error = %v", err)
	}
}

func TestReadXLSXRejectsInvalidCellRefs(t *testing.T) {
	for _, ref := range []string{"A0", "A", "1A", "A1B2", "$A$1", "A999999999999999999999"} {
		t.Run(ref, func(t *testing.T) {
			sheet := `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row><c r="` + ref + `"><v>1</v></c></row></sheetData></worksheet>`
			raw := makeXLSXTestArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sheet})
			if _, err := readXLSXRecords(bytes.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "单元格引用") {
				t.Fatalf("ref %q error = %v", ref, err)
			}
		})
	}
}

func TestReadXLSXRejectsTooManyRows(t *testing.T) {
	sheet := `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		strings.Repeat("<row/>", xlsxMaxRows+1) + `</sheetData></worksheet>`
	raw := makeXLSXTestArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sheet})
	if _, err := readXLSXRecords(bytes.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "行数超过限制") {
		t.Fatalf("row limit error = %v", err)
	}
}

func TestReadXLSXRejectsSparseCellExpansion(t *testing.T) {
	row := `<row><c r="` + xlsxCellRef(1, xlsxMaxColumns-1) + `"><v>0</v></c></row>`
	sheet := `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		strings.Repeat(row, xlsxMaxCells/xlsxMaxColumns+2) + `</sheetData></worksheet>`
	raw := makeXLSXTestArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sheet})
	if _, err := readXLSXRecords(bytes.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "单元格总数超过限制") {
		t.Fatalf("cell limit error = %v", err)
	}
}

func TestReadXLSXRejectsDecompressionLimit(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	payload, err := zw.Create("xl/media/payload.bin")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	remaining := xlsxMaxUncompressedBytes + 1
	for remaining > 0 {
		n := int64(len(chunk))
		if n > remaining {
			n = remaining
		}
		if _, err := payload.Write(chunk[:int(n)]); err != nil {
			t.Fatal(err)
		}
		remaining -= n
	}
	sheet, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sheet.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/></worksheet>`)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if int64(buf.Len()) > xlsxMaxArchiveBytes {
		t.Fatalf("test archive = %d bytes, exceeds compressed limit", buf.Len())
	}
	if _, err := readXLSXRecords(bytes.NewReader(buf.Bytes())); err == nil || !strings.Contains(err.Error(), "解压后总大小超过限制") {
		t.Fatalf("decompression limit error = %v", err)
	}
}

func makeXLSXTestArchive(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

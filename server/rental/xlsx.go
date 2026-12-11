package rental

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"smallgo/server/response"
)

const (
	xlsxMimeType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

	// 上传体积沿用导入接口既有的 2MB 限制；解压后的资源另外设上限，避免
	// 小型压缩包在内存中展开成超大 XML 或稀疏表格。
	xlsxMaxArchiveBytes      int64 = maxImportBytes
	xlsxMaxUncompressedBytes int64 = 64 << 20
	xlsxMaxXMLBytes          int64 = 32 << 20
	xlsxMaxRows                    = 100000
	xlsxMaxColumns                 = 1024
	xlsxMaxCells                   = 1000000
	xlsxMaxSharedStrings           = 100000
)

// writeXLSX 写出最小但完整的 xlsx。月份列使用 inlineStr + 文本格式，Excel/WPS
// 不会再自动把 2026-11 转成 Nov-26 日期；其余内容也按文本写入，避免公式注入。
func writeXLSX(c *gin.Context, filename string, rows [][]string) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writePart := func(name, content string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, content)
		return err
	}

	lastCell := "A1"
	if len(rows) > 0 {
		lastRow := len(rows)
		lastCol := 1
		for _, row := range rows {
			if len(row) > lastCol {
				lastCol = len(row)
			}
		}
		lastCell = xlsxCellRef(lastRow, lastCol-1)
	}

	parts := []struct{ name, content string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
		{"xl/worksheets/sheet1.xml", xlsxSheetXML(rows, lastCell)},
	}
	for _, part := range parts {
		if err := writePart(part.name, part.content); err != nil {
			_ = zw.Close()
			response.ErrorInternal(c, "导出失败")
			return
		}
	}
	if err := zw.Close(); err != nil {
		response.ErrorInternal(c, "导出失败")
		return
	}

	c.Header("Content-Type", xlsxMimeType)
	c.Header("Content-Disposition", "attachment; filename*=UTF-8''"+url.QueryEscape(filename))
	c.Data(http.StatusOK, xlsxMimeType, buf.Bytes())
}

func xlsxSheetXML(rows [][]string, lastCell string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><dimension ref="A1:`)
	b.WriteString(xlsxEscape(lastCell))
	b.WriteString(`"/><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><sheetFormatPr defaultRowHeight="15"/><sheetData>`)
	for i, row := range rows {
		b.WriteString(`<row r="`)
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(`">`)
		for j, value := range row {
			style := ""
			if j == 2 { // 月份列：显式文本格式，防止 Excel/WPS 自动转日期。
				style = ` s="1"`
			}
			b.WriteString(`<c r="`)
			b.WriteString(xlsxCellRef(i+1, j))
			b.WriteString(`" t="inlineStr"`)
			b.WriteString(style)
			b.WriteString(`><is><t xml:space="preserve">`)
			b.WriteString(xlsxEscape(value))
			b.WriteString(`</t></is></c>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData><autoFilter ref="A1:`)
	b.WriteString(xlsxEscape(lastCell))
	b.WriteString(`"/></worksheet>`)
	return b.String()
}

func xlsxCellRef(row, col int) string {
	return xlsxColName(col) + strconv.Itoa(row)
}

func xlsxColName(col int) string {
	if col < 0 {
		col = 0
	}
	var out [3]byte
	i := len(out)
	for {
		i--
		out[i] = byte('A' + col%26)
		col = col/26 - 1
		if col < 0 {
			break
		}
	}
	return string(out[i:])
}

func xlsxEscape(value string) string {
	value = xlsxSafeText(value)
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func xlsxSafeText(value string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\r':
			return r
		}
		if r >= 0x20 && r <= 0xD7FF {
			return r
		}
		if r >= 0xE000 && r <= 0xFFFD {
			return r
		}
		if r >= 0x10000 && r <= 0x10FFFF {
			return r
		}
		return -1
	}, value)
}

// readImportRecords 按文件内容识别 CSV/XLSX，不依赖上传文件名或扩展名。
func readImportRecords(r io.Reader) ([][]string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxImportBytes {
		return nil, fmt.Errorf("导入文件不能超过 2MB")
	}
	if len(raw) >= 4 && bytes.Equal(raw[:4], []byte{'P', 'K', 0x03, 0x04}) {
		return parseXLSXRecords(raw)
	}
	return readCSVRecords(bytes.NewReader(raw))
}

func readXLSXRecords(r io.Reader) ([][]string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, xlsxMaxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > xlsxMaxArchiveBytes {
		return nil, fmt.Errorf("xlsx 文件超过大小限制")
	}
	return parseXLSXRecords(raw)
}

func parseXLSXRecords(raw []byte) ([][]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("xlsx 文件无法读取")
	}
	if err := validateXLSXArchive(zr); err != nil {
		return nil, err
	}
	shared, err := readXLSXSharedStrings(zr)
	if err != nil {
		return nil, err
	}
	sheetFile := findXLSXPart(zr, "xl/worksheets/sheet1.xml")
	if sheetFile == nil {
		for _, f := range zr.File {
			if strings.HasPrefix(f.Name, "xl/worksheets/") && strings.HasSuffix(f.Name, ".xml") {
				sheetFile = f
				break
			}
		}
	}
	if sheetFile == nil {
		return nil, fmt.Errorf("xlsx 中找不到工作表")
	}
	sheetXML, err := readXLSXXMLPart(sheetFile)
	if err != nil {
		return nil, err
	}
	return parseXLSXSheet(sheetXML, shared)
}

func validateXLSXArchive(zr *zip.Reader) error {
	var total uint64
	for _, f := range zr.File {
		size := f.UncompressedSize64
		if size > uint64(xlsxMaxUncompressedBytes)-total {
			return fmt.Errorf("xlsx 解压后总大小超过限制（最多 %d MiB）", xlsxMaxUncompressedBytes>>20)
		}
		total += size
		name := strings.ToLower(f.Name)
		if (strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels")) && size > uint64(xlsxMaxXMLBytes) {
			return fmt.Errorf("xlsx 中单个 XML 文件超过大小限制（最多 %d MiB）", xlsxMaxXMLBytes>>20)
		}
	}
	return nil
}

func findXLSXPart(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func readXLSXXMLPart(file *zip.File) ([]byte, error) {
	if file.UncompressedSize64 > uint64(xlsxMaxXMLBytes) {
		return nil, fmt.Errorf("xlsx 中单个 XML 文件超过大小限制（最多 %d MiB）", xlsxMaxXMLBytes>>20)
	}
	r, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("xlsx 工作表无法读取")
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, xlsxMaxXMLBytes+1))
	if err != nil {
		return nil, fmt.Errorf("xlsx 工作表解析失败")
	}
	if int64(len(raw)) > xlsxMaxXMLBytes {
		return nil, fmt.Errorf("xlsx 中单个 XML 文件超过大小限制（最多 %d MiB）", xlsxMaxXMLBytes>>20)
	}
	return raw, nil
}

type xlsxCell struct {
	Ref    string `xml:"r,attr"`
	Type   string `xml:"t,attr"`
	Value  string `xml:"v"`
	Inline struct {
		Text string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"is"`
}

func parseXLSXSheet(data []byte, shared []string) ([][]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	records := make([][]string, 0)
	totalCells := 0
	inSheetData := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("xlsx 工作表解析失败")
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Local == "sheetData" {
				inSheetData = true
				continue
			}
			if !inSheetData || value.Name.Local != "row" {
				continue
			}
			if len(records) >= xlsxMaxRows {
				return nil, fmt.Errorf("xlsx 行数超过限制（最多 %d 行）", xlsxMaxRows)
			}
			row, err := readXLSXRow(decoder, value, shared, &totalCells)
			if err != nil {
				return nil, err
			}
			records = append(records, row)
		case xml.EndElement:
			if value.Name.Local == "sheetData" {
				inSheetData = false
			}
		}
	}
	return records, nil
}

func readXLSXRow(decoder *xml.Decoder, start xml.StartElement, shared []string, totalCells *int) ([]string, error) {
	cells := make([]string, 0)
	nextCol := 0
	cellCount := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("xlsx 工作表解析失败")
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Local != "c" {
				continue
			}
			cellCount++
			if cellCount > xlsxMaxColumns {
				return nil, fmt.Errorf("xlsx 列数超过限制（最多 %d 列）", xlsxMaxColumns)
			}
			var cell xlsxCell
			if err := decoder.DecodeElement(&cell, &value); err != nil {
				return nil, fmt.Errorf("xlsx 工作表解析失败")
			}
			col := nextCol
			if cell.Ref != "" {
				col, err = parseXLSXCellRef(cell.Ref)
				if err != nil {
					return nil, err
				}
			}
			if col < nextCol {
				col = nextCol
			}
			if col >= xlsxMaxColumns {
				return nil, fmt.Errorf("xlsx 列数超过限制（最多 %d 列）", xlsxMaxColumns)
			}
			if col >= len(cells) {
				add := col + 1 - len(cells)
				if *totalCells+add > xlsxMaxCells {
					return nil, fmt.Errorf("xlsx 单元格总数超过限制（最多 %d 个）", xlsxMaxCells)
				}
				for len(cells) <= col {
					cells = append(cells, "")
				}
				*totalCells += add
			}
			cells[col] = xlsxCellValue(cell.Type, cell.Value, cell.Inline.Text, cell.Inline.Runs, shared)
			nextCol = col + 1
		case xml.EndElement:
			if value.Name == start.Name {
				return trimTrailingEmpty(cells), nil
			}
		}
	}
}

type xlsxSharedString struct{ Text string }

func (s *xlsxSharedString) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	for {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Local == "t" {
				var text string
				if err := d.DecodeElement(&text, &value); err != nil {
					return err
				}
				b.WriteString(text)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				s.Text = b.String()
				return nil
			}
		}
	}
}

func readXLSXSharedStrings(zr *zip.Reader) ([]string, error) {
	file := findXLSXPart(zr, "xl/sharedStrings.xml")
	if file == nil {
		return nil, nil
	}
	data, err := readXLSXXMLPart(file)
	if err != nil {
		return nil, err
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	out := make([]string, 0)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("xlsx 共享字符串解析失败")
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "si" {
			continue
		}
		if len(out) >= xlsxMaxSharedStrings {
			return nil, fmt.Errorf("xlsx 共享字符串数量超过限制（最多 %d 个）", xlsxMaxSharedStrings)
		}
		var item xlsxSharedString
		if err := decoder.DecodeElement(&item, &start); err != nil {
			return nil, fmt.Errorf("xlsx 共享字符串解析失败")
		}
		out = append(out, item.Text)
	}
	return out, nil
}

func xlsxCellValue(cellType, value, inline string, runs []struct {
	Text string `xml:"t"`
}, shared []string) string {
	switch cellType {
	case "s":
		index, err := strconv.Atoi(strings.TrimSpace(value))
		if err == nil && index >= 0 && index < len(shared) {
			return shared[index]
		}
		return ""
	case "inlineStr":
		if inline != "" {
			return inline
		}
		var b strings.Builder
		for _, run := range runs {
			b.WriteString(run.Text)
		}
		return b.String()
	case "str":
		return value
	default:
		return value
	}
}

func xlsxColIndex(ref string) int {
	col, err := parseXLSXCellRef(ref)
	if err != nil {
		return -1
	}
	return col
}

func parseXLSXCellRef(ref string) (int, error) {
	i := 0
	col := 0
	for i < len(ref) {
		ch := ref[i]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		} else if ch < 'a' || ch > 'z' {
			break
		}
		col = col*26 + int(ch-'a'+1)
		if col > xlsxMaxColumns {
			return 0, fmt.Errorf("xlsx 列数超过限制（最多 %d 列）", xlsxMaxColumns)
		}
		i++
	}
	if i == 0 || i == len(ref) || ref[i] < '1' || ref[i] > '9' {
		return 0, fmt.Errorf("xlsx 单元格引用 %q 无效", ref)
	}
	row := 0
	for ; i < len(ref); i++ {
		ch := ref[i]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("xlsx 单元格引用 %q 无效", ref)
		}
		digit := int(ch - '0')
		if row > (xlsxMaxRows-digit)/10 {
			return 0, fmt.Errorf("xlsx 单元格引用 %q 超出范围", ref)
		}
		row = row*10 + digit
	}
	return col - 1, nil
}

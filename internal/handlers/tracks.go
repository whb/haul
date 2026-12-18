package handlers

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"haul/internal/geo"
	"haul/internal/track"
)

// queryShowZero 是否显示 0 公里轨迹（zero=1/true/on）
func queryShowZero(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// TracksPage 车辆轨迹页
func TracksPage(w http.ResponseWriter, r *http.Request) {
	all, _ := TrackFiles()
	SortTrackFilesByPlate(all)
	// 默认隐藏 0 公里轨迹，可通过列表顶部开关显示
	files := FilterZeroDistanceTracks(all, false)
	summary := TrackSummary()
	plates := TrackPlateGroups()
	daily := TrackDaily(0)

	var selected TrackFile
	if len(files) > 0 {
		id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
		if id > 0 {
			selected, _ = TrackFileByID(id)
		}
		if selected.ID == 0 {
			// 默认选中列表展示顺序中的第一辆车（按车型分组、组内按车牌排序）
			groups := GroupTrackFiles(files)
			if len(groups) > 0 && len(groups[0].Files) > 0 {
				selected = groups[0].Files[0]
			} else {
				selected = files[0]
			}
			// 列表记录不含起终点地址，重新读取完整记录以补全行程摘要
			if selected.ID > 0 {
				if full, err := TrackFileByID(selected.ID); err == nil {
					selected = full
				}
			}
		}
	}

	render(w, "tracks", pageData{
		Title: "车辆轨迹", Page: "tracks", Stats: Stats(), DateLabel: DateLabel(),
		TrackFiles: files, TrackSummary: summary, TrackPlates: plates,
		TrackDaily: daily, TrackFile: selected, SelectedID: selected.ID,
	})
}

// TrackFilesFrag htmx 轨迹文件列表片段
func TrackFilesFrag(w http.ResponseWriter, r *http.Request) {
	files, _ := TrackFiles()
	SortTrackFilesByPlate(files)
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	customer := r.URL.Query().Get("customer")
	showZero := queryShowZero(r.URL.Query().Get("zero"))
	var out []TrackFile
	for _, f := range files {
		if !showZero && IsZeroDistanceTrack(f) {
			continue
		}
		if customer != "" && customer != "all" && f.Customer != customer {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(f.Plate+" "+f.Customer+" "+f.SourceName), query) {
			continue
		}
		out = append(out, f)
	}
	selectedID, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	render(w, "track-file-list", pageData{TrackFiles: out, SelectedID: selectedID})
}

// TrackDetailFrag htmx 轨迹详情（车牌 + 三项统计）
func TrackDetailFrag(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	f, err := TrackFileByID(id)
	if err != nil {
		http.Error(w, "轨迹文件不存在", 404)
		return
	}
	render(w, "track-detail", pageData{TrackFile: f})
}

// TrackDataAPI 回放数据：返回轨迹点序列（前端做降采样与播放）
func TrackDataAPI(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	if id <= 0 {
		http.Error(w, "missing f", 400)
		return
	}
	f, err := TrackFileByID(id)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	// 默认返回清洗后的轨迹；?clean=0 返回原始轨迹用于对照
	wantRaw := r.URL.Query().Get("clean") == "0" || r.URL.Query().Get("raw") == "1"
	var points []TrackPoint
	cleaned := false
	removedCount := 0
	if wantRaw {
		points, err = TrackRawPoints(id)
	} else {
		points, err = TrackCleanPoints(id)
		if err == nil && len(points) > 0 {
			cleaned = true
			removedCount = f.RemovedCount
		} else {
			points, err = TrackRawPoints(id)
		}
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// 降采样：前端绘制上限，默认 4000 点
	maxPts := 4000
	if v, err := strconv.Atoi(r.URL.Query().Get("max")); err == nil && v > 0 && v <= 200000 {
		maxPts = v
	}
	sampled := downsample(points, maxPts)

	// 坐标系：数据库保存 GPS 原始的 WGS-84，高德地图要求 GCJ-02。
	// 默认输出 GCJ-02，否则轨迹会整体偏移约 500 米。
	// 传 coord=wgs84 可关闭转换，用于对照排查。
	convert := r.URL.Query().Get("coord") != "wgs84"

	out := make([]map[string]interface{}, 0, len(sampled))
	var sl, sa float64
	for _, p := range sampled {
		lng, lat := p.Lng, p.Lat
		if convert {
			lng, lat = geo.WGS84ToGCJ02(lng, lat)
		}
		sl += lng
		sa += lat
		out = append(out, map[string]interface{}{
			"t": effectiveTimeStr(p.ServerTime, p.DeviceTime), "lng": lng, "lat": lat,
			"speed": p.Speed, "dir": p.Direction, "addr": p.Address,
			"odo": p.Odometer, "state": p.Status, "alarm": p.Alarm,
		})
	}

	center := []float64{116.40, 39.90}
	if len(sampled) > 0 {
		center = []float64{sl / float64(len(sampled)), sa / float64(len(sampled))}
	}

	renderJSON(w, map[string]interface{}{
		"file": map[string]interface{}{
			"id": f.ID, "plate": f.Plate, "customer": f.Customer,
			"points": f.PointCount, "distance": f.DisplayDistanceKm(),
			"gpsDistance": f.DistanceKm,
			"start": f.StartTime, "end": f.EndTime, "maxSpeed": f.MaxSpeed,
		},
		"total":        len(points),
		"returned":     len(sampled),
		"center":       center,
		"coord":        map[bool]string{true: "gcj02", false: "wgs84"}[convert],
		"cleaned":      cleaned,
		"removedCount": removedCount,
		"rawTotal":     f.PointCount,
		"cleanTotal":   f.CleanPointCount,
		"points":       out,
	})
}

// downsample 等间隔降采样，始终保留首尾点
func downsample(pts []TrackPoint, max int) []TrackPoint {
	if max <= 0 || len(pts) <= max {
		return pts
	}
	step := float64(len(pts)-1) / float64(max-1)
	out := make([]TrackPoint, 0, max)
	for i := 0; i < max; i++ {
		idx := int(float64(i) * step)
		if idx >= len(pts) {
			idx = len(pts) - 1
		}
		out = append(out, pts[idx])
	}
	return out
}

// TrackImport 上传导入轨迹文件（支持多文件）
func TrackImport(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(512 << 20); err != nil {
		http.Error(w, "解析上传失败："+err.Error(), 400)
		return
	}
	showZero := queryShowZero(r.FormValue("zero"))
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		setToast(w, "请选择要导入的轨迹文件")
		renderTrackFilesOnly(w, showZero)
		return
	}

	tmpDir, err := os.MkdirTemp("", "haul-track-*")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer os.RemoveAll(tmpDir)

	okCount, failCount, totalPts := 0, 0, 0
	var firstErr string

	for _, fh := range files {
		src, err := fh.Open()
		if err != nil {
			failCount++
			if firstErr == "" {
				firstErr = err.Error()
			}
			continue
		}
		// 保留原始文件名（仅取 base，剔除路径）
		safeName := filepath.Base(filepath.Clean(fh.Filename))
		tmpPath := filepath.Join(tmpDir, safeName)
		dst, err := os.Create(tmpPath)
		if err != nil {
			src.Close()
			failCount++
			continue
		}
		if _, err := io.Copy(dst, src); err != nil {
			src.Close()
			dst.Close()
			failCount++
			continue
		}
		src.Close()
		dst.Close()

		tf, err := track.ParseFile(tmpPath)
		if err != nil {
			failCount++
			if firstErr == "" {
				firstErr = safeName + "：" + err.Error()
			}
			log.Printf("import %s: %v", safeName, err)
			continue
		}
		tf.SourceName = safeName
		saved, err := SaveTrackFile(tf)
		if err != nil {
			failCount++
			if firstErr == "" {
				firstErr = safeName + "：入库失败 " + err.Error()
			}
			log.Printf("save %s: %v", safeName, err)
			continue
		}
		okCount++
		totalPts += saved.CleanPointCount
	}

	msg := fmt.Sprintf("导入完成：成功 %d 个文件，共 %d 个轨迹点", okCount, totalPts)
	if failCount > 0 {
		msg = fmt.Sprintf("导入完成：成功 %d，失败 %d（%s）", okCount, failCount, firstErr)
	}
	setToast(w, msg)
	renderTrackFilesOnly(w, queryShowZero(r.FormValue("zero")))
	return
}

func renderTrackFilesOnly(w http.ResponseWriter, showZero bool) {
	files, _ := TrackFiles()
	SortTrackFilesByPlate(files)
	files = FilterZeroDistanceTracks(files, showZero)
	render(w, "track-file-list", pageData{TrackFiles: files})
}

// TrackExport 导出轨迹文件（?f=id&format=xlsx|csv）
func TrackExport(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	if id <= 0 {
		http.Error(w, "missing f", 400)
		return
	}
	f, err := TrackFileByID(id)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	// 默认导出处理后的轨迹，文件名不体现清洗过程；清洗对比页（ui=clean）保留“清洗后/原始”后缀
	rawExport := r.URL.Query().Get("clean") == "0"
	var points []TrackPoint
	if rawExport {
		points, err = TrackRawPoints(id)
	} else {
		points, err = TrackPoints(id)
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	rows := BuildExportRows(points, f)
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "xlsx"
	}

	suffix := "_轨迹"
	if r.URL.Query().Get("ui") == "clean" {
		suffix = "_轨迹_清洗后"
		if rawExport {
			suffix = "_轨迹_原始"
		}
	}
	filename := f.Plate + suffix + ".xlsx"
	if format == "csv" {
		filename = f.Plate + suffix + ".csv"
	}
	w.Header().Set("Content-Disposition", contentDisposition(filename))

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		// BOM：让 Excel 正确识别 UTF-8 中文
		if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
			return
		}
		cw := csv.NewWriter(w)
		_ = cw.Write(TrackExportHeaders())
		for _, row := range rows {
			rec := exportRowToRecord(row)
			_ = cw.Write(rec)
		}
		cw.Flush()
		return
	}

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	x := excelize.NewFile()
	defer x.Close()
	sheet := x.GetSheetName(0)
	if sheet == "" {
		sheet = "Sheet1"
	}
	for i, h := range TrackExportHeaders() {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = x.SetCellValue(sheet, cell, h)
	}
	for ri, row := range rows {
		rec := exportRowToRecord(row)
		for ci, v := range rec {
			cell, _ := excelize.CoordinatesToCellName(ci+1, ri+2)
			_ = x.SetCellValue(sheet, cell, v)
		}
	}
	// 冻结首行 + 列宽
	_ = x.SetPanes(sheet, &excelize.Panes{Freeze: true, Split: false, XSplit: 0, YSplit: 1,
		TopLeftCell: "A2", ActivePane: "bottomLeft"})
	_ = x.SetColWidth(sheet, "A", "AA", 14)
	_ = x.SetColWidth(sheet, "V", "V", 46)
	// 显式声明已用区域：excelize 在 SetColWidth 之后写入时不会回写 dimension，
	// 而 openpyxl 的 read_only 模式会信任 dimension 只读首格，导致文件看起来"只有 1 行"
	if len(rows) > 0 {
		lastCol, _ := excelize.ColumnNumberToName(len(TrackExportHeaders()))
		_ = x.SetSheetDimension(sheet, "A1:"+lastCol+strconv.Itoa(len(rows)+1))
	}
	// 先写入内存缓冲，成功后再整体写出，避免半截响应
	var buf bytes.Buffer
	if err := x.Write(&buf); err != nil {
		log.Printf("export xlsx: %v", err)
		http.Error(w, "生成 Excel 失败", 500)
		return
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		log.Printf("export xlsx write: %v", err)
	}
}

// exportRowToRecord 按表头顺序展开成一行（温度/湿度/油量列留空占位）
func exportRowToRecord(row TrackExportRow) []string {
	return []string{
		strconv.Itoa(row.Seq), row.Plate, row.Customer, row.ServerTime, row.DeviceTime,
		row.Status, row.DeviceCode, row.CardNo,
		strconv.Itoa(row.Speed), row.Direction, fmt.Sprintf("%.1f", row.Odometer),
		"-", "-", "-", "-", "-", "-", "-", "-", "0", "0",
		row.Address, row.Note,
		fmt.Sprintf("%.6f", row.Lng), fmt.Sprintf("%.6f", row.Lat),
		row.State, row.Alarm,
	}
}

// contentDisposition 生成兼容中文的下载头（RFC 5987）
func contentDisposition(name string) string {
	ascii := make([]rune, 0, len(name))
	for _, c := range name {
		if c < 128 {
			ascii = append(ascii, c)
		}
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		strings.TrimSpace(string(ascii)), urlEscape(name))
}

func urlEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// TrackDelete 删除轨迹文件
func TrackDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if id <= 0 {
		http.Error(w, "missing id", 400)
		return
	}
	if err := DeleteTrackFile(id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	setToast(w, "轨迹文件已删除")
	renderTrackFilesOnly(w, queryShowZero(r.FormValue("zero")))
}

// TrackImportServerDir 从服务器本地目录批量导入（演示数据用）
func TrackImportServerDir(w http.ResponseWriter, r *http.Request) {
	dir := strings.TrimSpace(r.FormValue("dir"))
	if dir == "" {
		setToast(w, "请填写服务器目录路径")
		renderTrackFilesOnly(w, queryShowZero(r.FormValue("zero")))
		return
	}
	okCount, failCount, totalPts := 0, 0, 0
	var firstErr string

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".xlsx" && ext != ".xls" {
			return nil
		}
		tf, err := track.ParseFile(path)
		if err != nil {
			failCount++
			if firstErr == "" {
				firstErr = filepath.Base(path) + "：" + err.Error()
			}
			return nil
		}
		saved, err := SaveTrackFile(tf)
		if err != nil {
			failCount++
			if firstErr == "" {
				firstErr = filepath.Base(path) + "：入库失败 " + err.Error()
			}
			return nil
		}
		okCount++
		totalPts += saved.CleanPointCount
		return nil
	})
	if err != nil {
		setToast(w, "目录读取失败："+err.Error())
		renderTrackFilesOnly(w, queryShowZero(r.FormValue("zero")))
		return
	}
	msg := fmt.Sprintf("导入完成：成功 %d 个文件，共 %d 个轨迹点", okCount, totalPts)
	if failCount > 0 {
		msg = fmt.Sprintf("导入完成：成功 %d，失败 %d（%s）", okCount, failCount, firstErr)
	}
	setToast(w, msg)
	renderTrackFilesOnly(w, queryShowZero(r.FormValue("zero")))
}

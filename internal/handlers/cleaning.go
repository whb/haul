package handlers

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"haul/internal/geo"
)

// CleanSegment 一处异常时段（5 分钟内连续出现的异常点合并展示）
type CleanSegment struct {
	ID        int                `json:"id"`
	StartSeq  int                `json:"start"`
	EndSeq    int                `json:"end"`
	Count     int                `json:"count"`
	StartTime string             `json:"startTime"`
	EndTime   string             `json:"endTime"`
	Reason    string             `json:"reason"`
	MaxDev    float64            `json:"maxDev"`
	Path      [][2]float64       `json:"path,omitempty"`
	Markers   []CleanMarker      `json:"markers,omitempty"`
	Points    []CleanPointDetail `json:"points,omitempty"`
}

// CleanPointDetail 异常段内被剔除点的明细（用于展开查看全部异常点）
type CleanPointDetail struct {
	Seq     int     `json:"seq"`
	Time    string  `json:"time"`
	Speed   int     `json:"speed"`
	Odo     float64 `json:"odo"`
	Dev     float64 `json:"dev"`
	Reason  string  `json:"reason"`
	Lng     float64 `json:"lng"`
	Lat     float64 `json:"lat"`
	Address string  `json:"address,omitempty"`
}

// CleanMarker 异常时段中的代表异常点（首点 / 偏离最大点 / 末点）
type CleanMarker struct {
	Seq    int     `json:"seq"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	T      string  `json:"t"`
	Speed  int     `json:"speed"`
	Odo    float64 `json:"odo"`
	Reason string  `json:"reason"`
	Dev    float64 `json:"dev"`
}

// CleanReasonCounts 异常原因计数
type CleanReasonCounts struct {
	Drift     int `json:"drift"`
	Jump      int `json:"jump"`
	OdoBack   int `json:"odoBack"`
	TimeEmpty int `json:"timeEmpty"`
}

func (c *CleanReasonCounts) add(reason string) {
	switch reason {
	case "drift":
		c.Drift++
	case "jump":
		c.Jump++
	case "odo-back":
		c.OdoBack++
	case "time-empty":
		c.TimeEmpty++
	}
}

func (c CleanReasonCounts) total() int { return c.Drift + c.Jump + c.OdoBack + c.TimeEmpty }

// cleanSegmentGapSeconds 同一异常时段的时间间隔阈值：异常点相隔不超过 5 分钟归为同一段
const cleanSegmentGapSeconds = 300

func parseCleanTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(trackTimeLayout, s, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// sameAnomalyBurst 判断相邻两个异常点是否属于同一异常时段
func sameAnomalyBurst(prev, cur TrackRemovedPoint) bool {
	if cur.RawSeq == prev.RawSeq+1 {
		return true
	}
	pt, ok1 := parseCleanTime(prev.Time())
	ct, ok2 := parseCleanTime(cur.Time())
	if ok1 && ok2 {
		gap := ct.Sub(pt)
		return gap >= 0 && gap <= cleanSegmentGapSeconds*time.Second
	}
	// 时间缺失时按原始下标近似
	return cur.RawSeq-prev.RawSeq <= 60
}

// buildCleanRuns 把按原始顺序排列的异常点按时间窗口合并成异常时段
func buildCleanRuns(removed []TrackRemovedPoint) [][]TrackRemovedPoint {
	var runs [][]TrackRemovedPoint
	for _, r := range removed {
		if n := len(runs); n > 0 {
			last := runs[n-1]
			if sameAnomalyBurst(last[len(last)-1], r) {
				runs[n-1] = append(last, r)
				continue
			}
		}
		runs = append(runs, []TrackRemovedPoint{r})
	}
	return runs
}

// buildCleanSegments 生成异常时段摘要（ID 顺序与 buildCleanRuns 一致）
func buildCleanSegments(removed []TrackRemovedPoint) ([]CleanSegment, CleanReasonCounts) {
	var counts CleanReasonCounts
	runs := buildCleanRuns(removed)
	out := make([]CleanSegment, 0, len(runs))
	for i, run := range runs {
		seg := CleanSegment{
			ID: i, StartSeq: run[0].RawSeq, EndSeq: run[len(run)-1].RawSeq, Count: len(run),
			StartTime: run[0].Time(), EndTime: run[len(run)-1].Time(),
		}
		reasonCount := map[string]int{}
		seg.Points = make([]CleanPointDetail, 0, len(run))
		for _, r := range run {
			reasonCount[r.Reason]++
			counts.add(r.Reason)
			if r.DeviationM > seg.MaxDev {
				seg.MaxDev = r.DeviationM
			}
			seg.Points = append(seg.Points, CleanPointDetail{
				Seq: r.RawSeq, Time: r.Time(), Speed: r.Speed, Odo: r.Odometer,
				Dev: r.DeviationM, Reason: r.Reason, Lng: r.Lng, Lat: r.Lat, Address: r.Address,
			})
		}
		// 取出现次数最多的原因作为该段主原因
		best, bestN := "", -1
		for reason, n := range reasonCount {
			if n > bestN || (n == bestN && reason < best) {
				best, bestN = reason, n
			}
		}
		seg.Reason = best
		out = append(out, seg)
	}
	return out, counts
}

// representativeMarkers 取异常时段的代表点：首点、偏离最大点、末点（去重）
func representativeMarkers(run []TrackRemovedPoint, conv func(float64, float64) (float64, float64)) []CleanMarker {
	if len(run) == 0 {
		return nil
	}
	maxIdx := 0
	for i := range run {
		if run[i].DeviationM > run[maxIdx].DeviationM {
			maxIdx = i
		}
	}
	pick := []int{0, maxIdx, len(run) - 1}
	seen := map[int]bool{}
	out := make([]CleanMarker, 0, 3)
	for _, idx := range pick {
		if seen[idx] {
			continue
		}
		seen[idx] = true
		r := run[idx]
		x, y := conv(r.Lng, r.Lat)
		out = append(out, CleanMarker{
			Seq: r.RawSeq, X: x, Y: y, T: r.Time(), Speed: r.Speed,
			Odo: r.Odometer, Reason: r.Reason, Dev: r.DeviationM,
		})
	}
	return out
}

// SortCleanFiles 清洗列表按剔除点数从多到少排序
func SortCleanFiles(files []TrackFile) {
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].RemovedCount != files[j].RemovedCount {
			return files[i].RemovedCount > files[j].RemovedCount
		}
		if files[i].Plate != files[j].Plate {
			return files[i].Plate < files[j].Plate
		}
		return files[i].ID < files[j].ID
	})
}

// loadCleanFiles 读取所有已清洗的轨迹文件
func loadCleanFiles() []TrackFile {
	all, _ := TrackFiles()
	out := make([]TrackFile, 0, len(all))
	for _, f := range all {
		if f.CleanVersion >= 1 {
			out = append(out, f)
		}
	}
	SortCleanFiles(out)
	return out
}

// cleanFilesFiltered 按搜索词过滤清洗列表
func cleanFilesFiltered(q string) []TrackFile {
	files := loadCleanFiles()
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return files
	}
	var out []TrackFile
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Plate+" "+f.Customer+" "+f.SourceName), q) {
			out = append(out, f)
		}
	}
	return out
}

func cleanDetailState(fileID int64) ([]CleanSegment, CleanReasonCounts) {
	removed, _ := TrackRemovedPoints(fileID)
	segs, counts := buildCleanSegments(removed)
	// 明细中的经纬度转换为地图展示坐标系（GCJ02），与地图标记位置一致
	for i := range segs {
		for j := range segs[i].Points {
			x, y := geo.WGS84ToGCJ02(segs[i].Points[j].Lng, segs[i].Points[j].Lat)
			segs[i].Points[j].Lng = math.Round(x*1e6) / 1e6
			segs[i].Points[j].Lat = math.Round(y*1e6) / 1e6
		}
	}
	return segs, counts
}

// CleaningPage 轨迹清洗页：左侧已清洗轨迹列表 + 地图前后对比 + 右侧异常段
func CleaningPage(w http.ResponseWriter, r *http.Request) {
	files := loadCleanFiles()
	summary := TrackSummary()

	var selected TrackFile
	if len(files) > 0 {
		id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
		if id > 0 {
			selected, _ = TrackFileByID(id)
		}
		// 只允许展示已清洗的文件
		if selected.ID == 0 || selected.CleanVersion < 1 {
			selected = files[0]
		}
	}
	segs, counts := cleanDetailState(selected.ID)

	render(w, "cleaning", pageData{
		Title: "轨迹清洗", Page: "cleaning", Stats: Stats(), DateLabel: DateLabel(),
		TrackFiles: files, TrackFile: selected, SelectedID: selected.ID,
		TrackSummary: summary, CleanSegments: segs, CleanReasons: counts,
	})
}

// CleaningListFrag htmx 已清洗轨迹列表片段
func CleaningListFrag(w http.ResponseWriter, r *http.Request) {
	files := cleanFilesFiltered(r.URL.Query().Get("q"))
	selectedID, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	render(w, "cleaning-list", pageData{TrackFiles: files, SelectedID: selectedID})
}

// CleaningDetailFrag htmx 选中轨迹的清洗摘要与异常段列表
func CleaningDetailFrag(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("f"), 10, 64)
	f, err := TrackFileByID(id)
	if err != nil {
		http.Error(w, "轨迹文件不存在", 404)
		return
	}
	segs, counts := cleanDetailState(id)
	render(w, "cleaning-detail", pageData{TrackFile: f, CleanSegments: segs, CleanReasons: counts})
}

// CleanCompareAPI 清洗前后对比数据
func CleanCompareAPI(w http.ResponseWriter, r *http.Request) {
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
	if f.CleanVersion < 1 {
		http.Error(w, "该轨迹尚未清洗", http.StatusConflict)
		return
	}

	raw, err := TrackRawPoints(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	clean, err := TrackCleanPoints(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	cleanSeqs, err := TrackCleanSeqs(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	removed, err := TrackRemovedPoints(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	convert := r.URL.Query().Get("coord") != "wgs84"
	conv := func(lng, lat float64) (float64, float64) {
		if convert {
			lng, lat = geo.WGS84ToGCJ02(lng, lat)
		}
		// 6 位小数约 0.1 米精度，足以展示轨迹并显著减小对比接口体积
		return math.Round(lng*1e6) / 1e6, math.Round(lat*1e6) / 1e6
	}

	maxPath := 12000
	if v, err := strconv.Atoi(r.URL.Query().Get("max")); err == nil && v > 0 && v <= 60000 {
		maxPath = v
	}

	samplePath := func(pts []TrackPoint) [][2]float64 {
		n := len(pts)
		if n == 0 {
			return [][2]float64{}
		}
		count := n
		if count > maxPath {
			count = maxPath
		}
		out := make([][2]float64, 0, count)
		if n <= maxPath {
			for _, p := range pts {
				x, y := conv(p.Lng, p.Lat)
				out = append(out, [2]float64{x, y})
			}
			return out
		}
		step := float64(n-1) / float64(count-1)
		for i := 0; i < count; i++ {
			idx := int(float64(i) * step)
			if idx >= n {
				idx = n - 1
			}
			x, y := conv(pts[idx].Lng, pts[idx].Lat)
			out = append(out, [2]float64{x, y})
		}
		return out
	}

	rawPath := samplePath(raw)
	cleanPath := samplePath(clean)

	// 清洗后保留的原始下标集合，用于确定异常时段结束后的下一个保留点
	keptSet := make(map[int]bool, len(cleanSeqs))
	for _, s := range cleanSeqs {
		keptSet[s] = true
	}

	segments, counts := buildCleanSegments(removed)
	runs := buildCleanRuns(removed)
	// 每段原始路径上限：异常时段可能持续较久，抽稀后仅用于红色高亮展示
	const maxSegPts = 500
	for i := range segments {
		if i >= len(runs) {
			break
		}
		run := runs[i]
		segments[i].Markers = representativeMarkers(run, conv)
		// 明细坐标与地图使用同一坐标系（GCJ02），6 位小数
		for j := range segments[i].Points {
			x, y := conv(segments[i].Points[j].Lng, segments[i].Points[j].Lat)
			segments[i].Points[j].Lng = x
			segments[i].Points[j].Lat = y
		}

		// 构造该异常时段的原始轨迹路径：起始可信点 → 时段内全部原始点 → 下一个保留点
		startIdx := run[0].AnchorSeq
		if startIdx < 0 || startIdx >= len(raw) {
			startIdx = run[0].RawSeq
		}
		endIdx := run[len(run)-1].RawSeq
		for j := endIdx + 1; j < len(raw); j++ {
			if keptSet[j] {
				endIdx = j
				break
			}
		}
		if endIdx >= len(raw) {
			endIdx = len(raw) - 1
		}
		if startIdx > endIdx {
			startIdx = endIdx
		}
		slice := raw[startIdx : endIdx+1]
		if len(slice) > maxSegPts {
			// 抽稀但保证首尾与所有被剔除点仍在路径中
			picked := make(map[int]bool, maxSegPts+len(run)+2)
			picked[0] = true
			picked[len(slice)-1] = true
			step := float64(len(slice)-1) / float64(maxSegPts-1)
			for k := 0; k < maxSegPts; k++ {
				picked[int(float64(k)*step)] = true
			}
			for _, rm := range run {
				if rm.RawSeq >= startIdx && rm.RawSeq <= endIdx {
					picked[rm.RawSeq-startIdx] = true
				}
			}
			sampled := make([]TrackPoint, 0, len(picked))
			for k := 0; k < len(slice); k++ {
				if picked[k] {
					sampled = append(sampled, slice[k])
				}
			}
			slice = sampled
		}
		path := make([][2]float64, 0, len(slice))
		for _, p := range slice {
			x, y := conv(p.Lng, p.Lat)
			path = append(path, [2]float64{x, y})
		}
		segments[i].Path = path
	}

	renderJSON(w, map[string]interface{}{
		"file": map[string]interface{}{
			"id": f.ID, "plate": f.Plate, "customer": f.Customer,
			"rawCount": f.PointCount, "cleanCount": f.CleanPointCount, "removedCount": f.RemovedCount,
			"cleanedAt": f.CleanedAt, "start": f.StartTime, "end": f.EndTime,
			"distance": f.DistanceKm, "maxSpeed": f.MaxSpeed,
		},
		"rawTotal":     len(raw),
		"cleanTotal":   len(clean),
		"removedTotal": len(removed),
		"reasons": map[string]int{
			"drift": counts.Drift, "jump": counts.Jump, "odoBack": counts.OdoBack, "timeEmpty": counts.TimeEmpty,
		},
		"cleanedAt": f.CleanedAt,
		"coord":     map[bool]string{true: "gcj02", false: "wgs84"}[convert],
		"rawPath":   rawPath,
		"cleanPath": cleanPath,
		"segments":  segments,
	})
}

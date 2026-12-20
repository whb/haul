package track

import (
	"testing"
	"time"
)

func baseTime() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
}

// 往返漂移：静止点跳出去又跳回，应被剔除并标记为 drift
func TestCleanDriftPoint(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0},
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0.Add(1 * time.Second)},
		// 漂移 1.5km 外后跳回
		{Lng: 116.4180, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0.Add(2 * time.Second)},
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0.Add(4 * time.Second)},
		{Lng: 116.4001, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0.Add(6 * time.Second)},
	}
	res := Clean(pts)
	if len(res.Removed) != 1 || res.Removed[0].Index != 2 || res.Removed[0].Reason != ReasonDrift {
		t.Fatalf("expected drift removal at idx 2, got %+v", res.Removed)
	}
	if len(res.KeptIndices) != 4 {
		t.Fatalf("expected 4 kept points, got %v", res.KeptIndices)
	}
	if res.Map[2] != 1 || res.Map[3] != 2 {
		t.Fatalf("unexpected map: %v", res.Map)
	}
}

// 位移-时间不一致：1 秒跳 2km，应标记为 jump
func TestCleanJump(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 60, Odometer: 100, Time: t0},
		{Lng: 116.4400, Lat: 39.9000, Speed: 60, Odometer: 100.1, Time: t0.Add(1 * time.Second)},
		{Lng: 116.4001, Lat: 39.9000, Speed: 60, Odometer: 100.2, Time: t0.Add(2 * time.Second)},
	}
	res := Clean(pts)
	// 中间点在后续 12 点内未回到 150m 内（第 3 点回到 8.5m 内），但速度 60>10 不走漂移规则
	if len(res.Removed) != 1 || res.Removed[0].Index != 1 || res.Removed[0].Reason != ReasonJump {
		t.Fatalf("expected jump removal at idx 1, got %+v", res.Removed)
	}
}

// 里程表倒流：odo 回退 0.5km 且位移足够大
func TestCleanOdoBack(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 50, Odometer: 200, Time: t0},
		{Lng: 116.4040, Lat: 39.9000, Speed: 50, Odometer: 199.5, Time: t0.Add(5 * time.Second)},
		{Lng: 116.4070, Lat: 39.9000, Speed: 50, Odometer: 200.3, Time: t0.Add(10 * time.Second)},
	}
	res := Clean(pts)
	if len(res.Removed) != 1 || res.Removed[0].Index != 1 || res.Removed[0].Reason != ReasonOdoBack {
		t.Fatalf("expected odo-back removal at idx 1, got %+v", res.Removed)
	}
}

// 正常行驶：高速下相邻点间距大但里程表同步增长，不应误删
func TestCleanKeepsNormalDriving(t *testing.T) {
	t0 := baseTime()
	pts := make([]CleanPoint, 0, 20)
	for i := 0; i < 20; i++ {
		// 每 5 秒约 200m（144km/h），里程表同步增加 0.2km
		pts = append(pts, CleanPoint{
			Lng: 116.4 + float64(i)*0.0024, Lat: 39.9,
			Speed: 140, Odometer: 1000 + float64(i)*0.2,
			Time: t0.Add(time.Duration(i*5) * time.Second),
		})
	}
	res := Clean(pts)
	if len(res.Removed) != 0 {
		t.Fatalf("normal driving should not be removed, got %+v", res.Removed)
	}
}

// 重锚保护：一个异常点之后进入新的持续行驶段，不应级联删除后续正常点
func TestCleanReanchor(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 100, Time: t0},
		// 单点异常，随后车辆在新的位置进入持续行驶段
		{Lng: 116.5000, Lat: 40.0000, Speed: 0, Odometer: 100, Time: t0.Add(1 * time.Second)},
	}
	// 之后 6 个点彼此自洽、每点相隔 10s / 约 256m，4 点即可构成重锚链
	for k := 0; k < 6; k++ {
		pts = append(pts, CleanPoint{
			Lng: 116.4600 + float64(k)*0.0030, Lat: 39.9200,
			Speed: 90, Odometer: 100.1 + float64(k)*0.25,
			Time: t0.Add(time.Duration(10+k*10) * time.Second),
		})
	}
	res := Clean(pts)
	if len(res.Removed) != 1 || res.Removed[0].Index != 1 {
		t.Fatalf("expected only anomaly idx 1 removed, got %+v", res.Removed)
	}
	if len(res.KeptIndices) != len(pts)-1 {
		t.Fatalf("expected reanchored chain kept, kept=%d/%d", len(res.KeptIndices), len(pts))
	}
	if res.KeptIndices[len(res.KeptIndices)-1] != len(pts)-1 {
		t.Fatalf("tail normal point should be kept, kept=%v removed=%+v", res.KeptIndices, res.Removed)
	}
}

// 时间为空：设备时间缺失的点单独标记为 time-empty，不按位移跳变处理
func TestCleanTimeEmpty(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 60, Odometer: 100, Time: t0},
		{Lng: 116.4001, Lat: 39.9000, Speed: 60, Odometer: 100.01}, // 时间为空
		{Lng: 116.4002, Lat: 39.9000, Speed: 60, Odometer: 100.02, Time: t0.Add(2 * time.Second)},
		{Lng: 116.4003, Lat: 39.9000, Speed: 60, Odometer: 100.03}, // 时间为空
	}
	res := Clean(pts)
	if len(res.Removed) != 2 {
		t.Fatalf("expected 2 time-empty removals, got %+v", res.Removed)
	}
	for _, rm := range res.Removed {
		if rm.Reason != ReasonTimeEmpty {
			t.Fatalf("expected time-empty reason, got %+v", rm)
		}
	}
	if res.Removed[0].Index != 1 || res.Removed[1].Index != 3 {
		t.Fatalf("unexpected removed indices: %+v", res.Removed)
	}
	if len(res.KeptIndices) != 2 || res.KeptIndices[0] != 0 || res.KeptIndices[1] != 2 {
		t.Fatalf("unexpected kept indices: %v", res.KeptIndices)
	}
}

// 时间缺口切段：间隔超过 5 分钟视为不连续，缺口后的远距离点/里程表回退不判为异常
func TestCleanGapSegment(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 60, Odometer: 100.0, Time: t0},
		// 10 分钟后出现在 200km 外，且里程表读数更小：无缺口时会被判 jump/odo-back
		{Lng: 116.4000, Lat: 41.0000, Speed: 60, Odometer: 99.0, Time: t0.Add(10 * time.Minute)},
		// 缺口后同段内的正常连续点仍按常规判定
		{Lng: 116.4010, Lat: 41.0000, Speed: 60, Odometer: 99.1, Time: t0.Add(10*time.Minute + 6*time.Second)},
	}
	res := Clean(pts)
	if len(res.Removed) != 0 {
		t.Fatalf("cross-gap segment should start fresh without removals, got %+v", res.Removed)
	}
	if len(res.KeptIndices) != 3 {
		t.Fatalf("expected all 3 points kept, got %v", res.KeptIndices)
	}
}

// 缺口后首点仍可正常作为新段锚点：后续同段异常点照常剔除
func TestCleanGapThenAnomaly(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 60, Odometer: 100.0, Time: t0},
		{Lng: 116.4000, Lat: 41.0000, Speed: 60, Odometer: 100.0, Time: t0.Add(10 * time.Minute)},
		// 缺口后同段内 1 秒跳 5km（超 160km/h 门限）→ jump
		{Lng: 116.4600, Lat: 41.0000, Speed: 60, Odometer: 100.1, Time: t0.Add(10*time.Minute + time.Second)},
		{Lng: 116.4010, Lat: 41.0000, Speed: 60, Odometer: 100.2, Time: t0.Add(10*time.Minute + 6*time.Second)},
	}
	res := Clean(pts)
	if len(res.Removed) != 1 || res.Removed[0].Index != 2 || res.Removed[0].Reason != ReasonJump {
		t.Fatalf("expected jump removal at idx 2 within new segment, got %+v", res.Removed)
	}
}

// 首点时间为空：不应作为可信锚点，后续正常点仍按时间连续性判定
func TestCleanLeadingTimeEmpty(t *testing.T) {
	t0 := baseTime()
	pts := []CleanPoint{
		{Lng: 116.4000, Lat: 39.9000, Speed: 60, Odometer: 100}, // 时间为空
		{Lng: 116.4001, Lat: 39.9000, Speed: 60, Odometer: 100.1, Time: t0},
		{Lng: 116.4002, Lat: 39.9000, Speed: 60, Odometer: 100.2, Time: t0.Add(2 * time.Second)},
	}
	res := Clean(pts)
	if len(res.Removed) != 1 || res.Removed[0].Index != 0 || res.Removed[0].Reason != ReasonTimeEmpty {
		t.Fatalf("expected leading time-empty removal, got %+v", res.Removed)
	}
	if len(res.KeptIndices) != 2 || res.KeptIndices[0] != 1 || res.KeptIndices[1] != 2 {
		t.Fatalf("unexpected kept indices: %v", res.KeptIndices)
	}
}

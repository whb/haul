package track

import (
	"math"
	"testing"
	"time"
)

// GPS 里程统计：跳过静止抖动与跨时间缺口，正常行驶段照常累计
func TestSummarizeSkipsStationaryAndGap(t *testing.T) {
	t0 := baseTime()
	file := &File{Points: []Point{
		// A：静止起点
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 100, DeviceTime: t0},
		// B：6 秒后坐标抖动约 8.6m，速度仍为 0、里程表不变 → 不计距离
		{Lng: 116.4001, Lat: 39.9000, Speed: 0, Odometer: 100, DeviceTime: t0.Add(6 * time.Second)},
		// C：开始行驶，B→C 约 0.42km → 计入
		{Lng: 116.4050, Lat: 39.9000, Speed: 60, Odometer: 100.4, DeviceTime: t0.Add(12 * time.Second)},
		// D：1 小时后出现在远处（时间缺口 > 5 分钟）→ 不计入
		{Lng: 116.5000, Lat: 39.9000, Speed: 60, Odometer: 105, DeviceTime: t0.Add(3612 * time.Second)},
		// E：缺口后正常行驶 10 秒约 0.85km → 计入
		{Lng: 116.5100, Lat: 39.9000, Speed: 60, Odometer: 105.9, DeviceTime: t0.Add(3622 * time.Second)},
	}}
	got := Summarize(file).DistanceKm
	want := HaversineKm(39.9000, 116.4001, 39.9000, 116.4050) +
		HaversineKm(39.9000, 116.5000, 39.9000, 116.5100)
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("distance=%.6f, want %.6f", got, want)
	}
	// 若不跳过静止抖动与缺口，距离会明显更大
	if got >= 5.0 {
		t.Fatalf("distance should exclude stationary jitter and cross-gap jump, got %.3f", got)
	}
}

// 无里程表/速度字段场景：相邻点速度均为 0 且里程表相同，全部按静止处理
func TestSummarizeAllStationary(t *testing.T) {
	t0 := baseTime()
	file := &File{Points: []Point{
		{Lng: 116.4000, Lat: 39.9000, Speed: 0, Odometer: 0, DeviceTime: t0},
		{Lng: 116.4010, Lat: 39.9000, Speed: 0, Odometer: 0, DeviceTime: t0.Add(6 * time.Second)},
		{Lng: 116.4020, Lat: 39.9000, Speed: 0, Odometer: 0, DeviceTime: t0.Add(12 * time.Second)},
	}}
	if got := Summarize(file).DistanceKm; got != 0 {
		t.Fatalf("stationary-only track distance=%v, want 0", got)
	}
}

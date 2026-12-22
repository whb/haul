package track

import (
	"math"
	"time"
)

// CleanVersion 清洗算法版本。算法调整后自增，启动时会自动对旧版本数据重新清洗。
// v2：排序与时间判定统一改用设备时间 device_time，避免异常的 server_time 乱序/重复导致误判。
// v3：设备时间为空单独归类为 time-empty（时间为空），不再回退服务器时间或混入位移跳变。
// v4：相邻点设备时间间隔超过 5 分钟视为时间缺口，不跨缺口做位移/漂移/里程表判定，避免离线前后两点被硬连成假轨迹。
const CleanVersion = 4

// 清洗参数（与前端原型验证过的阈值保持一致）
const (
	cleanFarM        = 350.0 // 离群判定距离（米）
	cleanReturnM     = 150.0 // 回跳判定距离（米）
	cleanLookahead   = 12    // 回跳查找窗口（点）
	cleanOdoEps      = 0.15  // 里程表最小增长（公里）
	cleanSpeedEps    = 10    // 低速阈值（km/h）
	cleanMaxSpeedKmh = 160.0 // 物理上合理的最快速度
	cleanGateBaseM   = 200.0 // 位移判定基础容差（米）
	cleanOdoBackKm   = 0.25  // 里程表倒流阈值（公里）
	cleanGapS        = 300.0 // 时间缺口阈值（秒）：相邻点间隔超过则切段，不做跨段判定

	cleanReanchorPoints = 4     // 重锚所需最少连续点数
	cleanReanchorSpanS  = 30.0  // 重锚所需最短时间跨度（秒）
	cleanReanchorOdoKm  = 2.5   // 重锚链与当前可信点的里程差上限（公里）
	cleanReanchorMoveM  = 500.0 // 重锚链首末位移下限（米）
)

// 判定参数对外导出，供异常明细展示计算过程时与算法保持同一套阈值。
const (
	CleanJumpBaseM      = cleanGateBaseM
	CleanMaxSpeedKmh    = cleanMaxSpeedKmh
	CleanOdoBackKm      = cleanOdoBackKm
	CleanDriftFarM      = cleanFarM
	CleanDriftReturnM   = cleanReturnM
	CleanDriftOdoEps    = cleanOdoEps
	CleanDriftSpeedMax  = cleanSpeedEps
	CleanDriftLookahead = cleanLookahead
	CleanGapS           = cleanGapS
)

const (
	ReasonDrift     = "drift"      // 往返漂移：跳出去又跳回
	ReasonJump      = "jump"       // 位移-时间不一致（物理上不可能）
	ReasonOdoBack   = "odo-back"   // 里程表倒流
	ReasonTimeEmpty = "time-empty" // 时间为空：设备时间缺失或无法解析
)

// CleanPoint 清洗算法所需的点字段
type CleanPoint struct {
	Lng      float64
	Lat      float64
	Speed    int
	Odometer float64
	Time     time.Time
}

// CleanRemoval 被剔除的点及其判定依据
type CleanRemoval struct {
	Index       int     // 在原始点序列中的下标
	Reason      string  // ReasonDrift / ReasonJump / ReasonOdoBack / ReasonTimeEmpty
	AnchorIndex int     // 判定时使用的可信点下标
	DistanceM   float64 // 距可信点的球面距离（米）
	OdoDelta    float64 // 相对可信点的里程表变化（公里）
}

// CleanResult 清洗结果
type CleanResult struct {
	KeptIndices []int          // 保留点在原始序列中的下标（升序）
	Removed     []CleanRemoval // 被剔除的点（按原始下标升序）
	Map         []int          // 原始下标 -> 清洗后下标；被剔除点指向前一个保留点
}

func cleanDistM(a, b CleanPoint) float64 {
	return HaversineKm(a.Lat, a.Lng, b.Lat, b.Lng) * 1000
}

func cleanTS(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}

// cleanCompatible 判断两点是否"物理连续"：
// 位移不超过 基础容差 + 最高速度 × 时间差，且里程表未大幅倒流。
func cleanCompatible(a, b CleanPoint) (bool, string) {
	if a.Time.IsZero() || b.Time.IsZero() {
		return false, ReasonTimeEmpty
	}
	d := cleanDistM(a, b)
	dt := cleanTS(b.Time) - cleanTS(a.Time)
	if dt < 0 {
		dt = 0
	}
	if d > cleanGateBaseM+(cleanMaxSpeedKmh/3.6)*dt {
		return false, ReasonJump
	}
	if b.Odometer-a.Odometer < -cleanOdoBackKm && d > cleanGateBaseM {
		return false, ReasonOdoBack
	}
	return true, ""
}

// Clean 剔除 GPS 异常漂移点，是前端原型的 Go 移植版本（后端全量执行）。
//
// 判定条件（逐点相对"可信点"比较，全部保守）：
//  1. 时间为空：设备时间缺失或无法解析，单独标记为 time-empty 并剔除。
//  2. 往返漂移：距可信点 > 350m、里程表几乎不变且低速，且之后 12 个点内
//     坐标回到可信点 150m 内（确认是"跳出去又跳回"，而不是真的驶离）。
//  3. 位移-时间一致性：位移超过 200m + 160km/h × 时间差。
//  4. 里程表倒流：回退超过 0.25km 且位移超过 200m。
//  5. 重锚保护：被拒点若彼此自洽、持续 ≥30 秒且确实在移动的连续链（≥4 点），
//     说明车辆进入了新的行驶段而非异常，切换可信点，避免误删后续正常轨迹。
//  6. 时间缺口切段：相邻有效点间隔 > 5 分钟（隧道离线、设备休眠等）视为不连续，
//     缺口后的首点直接作为新段可信点，不跨缺口做漂移/跳变/里程表倒流判定。
func Clean(points []CleanPoint) CleanResult {
	n := len(points)
	if n == 0 {
		return CleanResult{}
	}

	type candidate struct {
		idx         int
		reason      string
		anchorIndex int
		distanceM   float64
		odoDelta    float64
	}

	kept := make([]int, 0, n)
	removed := make([]CleanRemoval, 0, 16)
	run := make([]candidate, 0, 8)

	// flushRun 将候选链中尚未重锚的拒绝点正式标记为剔除
	flushRun := func() {
		for _, c := range run {
			removed = append(removed, CleanRemoval{
				Index: c.idx, Reason: c.reason, AnchorIndex: c.anchorIndex,
				DistanceM: c.distanceM, OdoDelta: c.odoDelta,
			})
		}
		run = run[:0]
	}

	for i := 0; i < n; i++ {
		p := points[i]
		// 0) 时间为空：设备时间缺失/无法解析，单独归类，不参与位移判定也不作可信锚点
		if p.Time.IsZero() {
			flushRun()
			removed = append(removed, CleanRemoval{Index: i, Reason: ReasonTimeEmpty, AnchorIndex: -1})
			continue
		}
		if len(kept) == 0 {
			kept = append(kept, i)
			continue
		}
		anchorIdx := kept[len(kept)-1]
		anchor := points[anchorIdx]
		// 时间缺口切段：与上一可信点间隔超过阈值，说明数据不连续，当前点直接作为新段起点
		if gap := cleanTS(p.Time) - cleanTS(anchor.Time); gap > cleanGapS {
			flushRun()
			kept = append(kept, i)
			continue
		}
		d := cleanDistM(anchor, p)
		dodo := p.Odometer - anchor.Odometer
		bad := ""

		// 1) 往返漂移：跳出去又跳回
		if d > cleanFarM && math.Abs(dodo) < cleanOdoEps && p.Speed <= cleanSpeedEps {
			end := i + 1 + cleanLookahead
			if end > n {
				end = n
			}
			for j := i + 1; j < end; j++ {
				// 时间缺口后的点不参与"跳出去又跳回"的回看判定
				if gap := cleanTS(points[j].Time) - cleanTS(points[j-1].Time); points[j].Time.IsZero() || gap > cleanGapS {
					break
				}
				if cleanDistM(anchor, points[j]) < cleanReturnM {
					bad = ReasonDrift
					break
				}
			}
		}
		// 2) 位移-时间-里程表一致性
		if bad == "" {
			if ok, reason := cleanCompatible(anchor, p); !ok {
				bad = reason
			}
		}

		if bad == "" {
			flushRun()
			kept = append(kept, i)
			continue
		}

		// 被拒点：如果彼此自洽则累积成候选链，达到条件后重锚为新行驶段
		if len(run) > 0 {
			if ok, _ := cleanCompatible(points[run[len(run)-1].idx], p); ok {
				run = append(run, candidate{idx: i, reason: bad, anchorIndex: anchorIdx, distanceM: d, odoDelta: dodo})
			} else {
				flushRun()
				run = append(run, candidate{idx: i, reason: bad, anchorIndex: anchorIdx, distanceM: d, odoDelta: dodo})
			}
		} else {
			run = append(run, candidate{idx: i, reason: bad, anchorIndex: anchorIdx, distanceM: d, odoDelta: dodo})
		}

		if len(run) >= cleanReanchorPoints {
			first := points[run[0].idx]
			last := points[run[len(run)-1].idx]
			tSpan := cleanTS(last.Time) - cleanTS(first.Time)
			odoDiff := math.Abs(first.Odometer - anchor.Odometer)
			moved := cleanDistM(first, last)
			if tSpan >= cleanReanchorSpanS && odoDiff <= cleanReanchorOdoKm && moved >= cleanReanchorMoveM {
				for _, c := range run {
					kept = append(kept, c.idx)
				}
				run = run[:0]
				continue
			}
		}
	}
	flushRun()

	// 建立原始下标 -> 清洗后下标的映射；被剔除点指向前一个保留点
	mapping := make([]int, n)
	last := 0
	ci := 0
	for i := 0; i < n; i++ {
		if ci < len(kept) && kept[ci] == i {
			last = ci
			ci++
		}
		mapping[i] = last
	}

	return CleanResult{KeptIndices: kept, Removed: removed, Map: mapping}
}

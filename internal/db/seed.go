package db

import (
	"database/sql"
	"fmt"
	"math/rand"

	"haul/internal/geo"
)

var driverNames = []string{
	"张伟", "李强", "王芳", "刘洋", "陈静", "杨勇", "赵敏", "黄磊",
	"周杰", "吴涛", "徐明", "孙丽", "马超", "朱峰", "胡军", "郭亮",
	"林峰", "何静", "高翔", "罗强", "郑凯", "梁爽", "谢军", "唐敏",
}

var vehicleModels = []string{
	"福特全顺", "奔驰凌特", "大众克拉夫特", "五十铃 NPR", "道奇 ProMaster",
	"雷诺 Master", "依维柯 Daily", "福特 E 系列",
}

var stopPlaces = []struct{ name, addr string }{
	{"亦庄配送中心", "荣华南路2号"},
	{"国贸配送点", "建国路88号"},
	{"三里屯门店", "三里屯路19号"},
	{"中关村药房", "中关村大街27号"},
	{"望京配送站", "望京街8号"},
	{"西单商场", "西单北大街45号"},
	{"金融街网点", "金融街15号"},
	{"朝阳公园花店", "朝阳公园南路1号"},
	{"前门书店", "前门大街30号"},
	{"王府井咖啡", "王府井大街9号"},
	{"CBD烘焙坊", "光华路6号"},
	{"海淀洗衣店", "花园路6号"},
	{"丰台药房", "丰台路12号"},
	{"簋街美食城", "东直门内大街5号"},
	{"五道口超市", "成府路28号"},
	{"双井牙科", "广渠路21号"},
}

var avatarColors = []string{"#B82F13", "#5D6B63", "#8A6D54", "#6B5B7B", "#3F6B74", "#9E6B57", "#4F6E52", "#7A5A63"}

func seed(database *sql.DB) error {
	r := rand.New(rand.NewSource(20261014))
	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 司机
	driverIDs := make([]int64, 0, 48)
	for i := 0; i < 48; i++ {
		name := driverNames[i%len(driverNames)]
		res, err := tx.Exec(`INSERT INTO drivers (name, phone, email, avatar, avatar_bg, license, status, joined_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			name,
			fmt.Sprintf("+86 10 6666 %04d", 1000+i),
			fmt.Sprintf("driver%02d@xianglong.wuliu", i+1),
			string([]rune(name)[0]),
			avatarColors[i%len(avatarColors)],
			fmt.Sprintf("DL-%d-%d", 480000+i, 100+i),
			map[bool]string{true: "on_duty", false: "off_duty"}[i%7 != 0],
			fmt.Sprintf("%d年%d月%d日", 2019+i%6, 1+i%12, 1+i%28),
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		driverIDs = append(driverIDs, id)
	}

	// 车辆 + 路线 + 站点
	statuses := []string{"moving", "moving", "moving", "moving", "moving", "moving", "delayed", "idle", "returning", "moving"}
	for i := 0; i < 48; i++ {
		code := fmt.Sprintf("VAN-%03d", 214+i*3)
		if i%9 == 2 {
			code = fmt.Sprintf("TRK-%03d", 31+i*3)
		}
		model := vehicleModels[i%len(vehicleModels)]
		status := statuses[i%len(statuses)]
		load := 30 + r.Intn(68)
		speed := 0
		if status == "moving" {
			speed = 18 + r.Intn(28)
		} else if status == "delayed" {
			speed = 6 + r.Intn(12)
			load += 5
		}
		fuel := 35 + r.Intn(63)
		x := 120 + r.Float64()*760
		y := 80 + r.Float64()*560
		min := 5 + r.Intn(35)
		eta := fmt.Sprintf("%02d:%02d", 13+(14+min)/60, (14+min)%60)
		// 第一辆车固定为设计稿 VAN-214
		if i == 0 {
			code, model, status, load, speed, fuel, x, y, eta = "VAN-214", "福特全顺", "moving", 68, 34, 72, 580, 490, "14:48"
		}

		res, err := tx.Exec(`INSERT INTO vehicles (code, model, plate, driver_id, status, load_pct, speed_kmh, fuel_pct, x, y, eta, last_seen, odometer, delay_min)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			code, model, fmt.Sprintf("京A·%05d", 10000+i*7), driverIDs[i], status, load, speed, fuel,
			x, y, eta, fmt.Sprintf("%02d:%02d", 14, 32), 12000+i*1370, map[string]int{"delayed": 12, "moving": 0, "idle": 0, "returning": 3}[status],
		)
		if err != nil {
			return err
		}
		vid, _ := res.LastInsertId()
		if _, err := tx.Exec("UPDATE drivers SET vehicle_id=? WHERE id=?", vid, driverIDs[i]); err != nil {
			return err
		}

		// 路线
		routeCode := fmt.Sprintf("线路 N%d", 8+i)
		if i == 0 {
			routeCode = "线路 N7"
		}
		routeStatus := "active"
		if status == "idle" {
			routeStatus = "planned"
		} else if status == "returning" {
			routeStatus = "completed"
		}
		stopsTotal := 4 + i%4
		stopsDone := stopsTotal / 2
		if i == 0 {
			stopsTotal = 6
			stopsDone = 2
		}
		if routeStatus == "planned" {
			stopsDone = 0
		}
		if routeStatus == "completed" {
			stopsDone = stopsTotal
		}
		rres, err := tx.Exec(`INSERT INTO routes (code, name, vehicle_id, status, progress, eta, started_at, distance_km)
			VALUES (?,?,?,?,?,?,?,?)`,
			routeCode, fmt.Sprintf("%s · %s", code, pickupArea(i)), vid, routeStatus,
			stopsDone*100/stopsTotal, eta, "08:10", 42.5+float64(i)*1.7,
		)
		if err != nil {
			return err
		}
		rid, _ := rres.LastInsertId()
		if _, err := tx.Exec("UPDATE vehicles SET route_id=? WHERE id=?", rid, vid); err != nil {
			return err
		}

		// 站点
		for s := 0; s < stopsTotal; s++ {
			place := stopPlaces[(i*3+s)%len(stopPlaces)]
			name, address := place.name, place.addr
			st := "pending"
			if s < stopsDone {
				st = "delivered"
			} else if s == stopsDone && status == "delayed" {
				st = "pending"
			}
			sx := 100 + float64((i*47+s*130)%800)
			sy := 70 + float64((i*71+s*97)%560)
			// 设计稿 VAN-214 的站点坐标，与 SVG 路线折线一致
			if i == 0 {
				pts := [][2]float64{{178, 595}, {286, 445}, {395, 380}, {580, 490}, {660, 340}, {700, 320}}
				sx, sy = pts[s][0], pts[s][1]
				names := []string{"亦庄配送中心", "国贸配送点", "三里屯门店", "中关村药房", "望京配送站", "西单商场"}
				addrs := []string{"北京亦庄经济开发区荣华南路2号", "建国路88号", "三里屯路19号", "中关村大街27号", "望京街8号", "西单北大街45号"}
				name, address = names[s], addrs[s]
			}
			stopETA := fmt.Sprintf("%02d:%02d", 8+s*2, (s*37+i)%60)
			if i == 0 {
				etas := []string{"08:10", "12:02", "12:26", "14:48", "15:20", "15:55"}
				stopETA = etas[s]
			}
			delivered := ""
			if st == "delivered" {
				delivered = stopETA
			}
			if _, err := tx.Exec(`INSERT INTO stops (route_id, seq, name, address, status, eta, delivered_at, parcels, note, x, y, lat, lng, phone)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				rid, s+1, name, address, st, stopETA, delivered, 1+r.Intn(6),
				map[bool]string{true: "已签收 · 前台代收", false: "待送达 · 2 件"}[st == "delivered"],
				sx, sy, geo.ToLat(sy), geo.ToLng(sx), fmt.Sprintf("+86 10 6666 %04d", 2000+i),
			); err != nil {
				return err
			}
		}
	}

	// 告警
	alertSeed := []struct {
		vid  int
		sev  string
		title, msg, at string
	}{
		{7, "warning", "配送延误", "建国路拥堵 · 预计延误 12 分钟", "14:21"},
		{3, "critical", "油量过低", "TRK-037 油量仅 14% · 最近加油站 3.2 公里", "14:08"},
		{16, "warning", "站点跳过", "王府井咖啡 · 未获取签收", "13:52"},
		{28, "info", "保养到期", "VAN-295 距保养还有 240 公里", "13:30"},
		{11, "info", "司机休息", "VAN-244 按计划休息至 14:40", "13:12"},
	}
	for _, a := range alertSeed {
		if _, err := tx.Exec(`INSERT INTO alerts (vehicle_id, severity, title, message, created_at, resolved) VALUES (?,?,?,?,?,0)`,
			a.vid, a.sev, a.title, a.msg, a.at); err != nil {
			return err
		}
	}

	// 事件
	eventSeed := []struct{ vid int; typ, msg, at string }{
		{1, "departed", "已从亦庄配送中心出发", "08:10"},
		{1, "delivered", "已送达国贸配送点", "12:02"},
		{1, "delivered", "已送达王府井咖啡", "12:26"},
		{7, "delayed", "建国路缓行", "14:21"},
		{3, "fuel", "油量低于 20%", "14:08"},
		{1, "enroute", "正在前往中关村药房", "14:32"},
	}
	for _, e := range eventSeed {
		if _, err := tx.Exec(`INSERT INTO events (vehicle_id, type, message, created_at) VALUES (?,?,?,?)`, e.vid, e.typ, e.msg, e.at); err != nil {
			return err
		}
	}

	// 消息
	msgSeed := []struct{ vid int; text, from, at string }{
		{1, "我在建国路，16 分钟后到。", "driver", "14:29"},
		{1, "收到。到药房后请电话联系。", "dispatcher", "14:30"},
		{1, "好的。载重 68%，油量 72%。", "driver", "14:31"},
	}
	for _, m := range msgSeed {
		if _, err := tx.Exec(`INSERT INTO messages (vehicle_id, text, sender, created_at) VALUES (?,?,?,?)`, m.vid, m.text, m.from, m.at); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func pickupArea(i int) string {
	areas := []string{"国贸配送环线", "亦庄快线", "中关村巡回线", "长安街专线", "朝阳公园环线", "西单商圈线"}
	return areas[i%len(areas)]
}

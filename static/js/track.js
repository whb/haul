/**
 * Haul 车辆轨迹回放（高德地图 JS API v2）
 * - 从 /api/track-data 拉取指定文件的轨迹点
 * - 绘制完整轨迹（浅灰）+ 已驶过轨迹（正红）
 * - 播放/暂停、倍速、进度拖动、点击表格行跳转
 */
(function () {
  'use strict';

  var map = null;
  var points = [];
  var fullLine = null;
  var passedLine = null;
  var carMarker = null;
  var startMarker = null;
  var endMarker = null;
  var restMarkers = [];     // 长时停车（速度为零超过 2 小时）的休息点标志
  var restAreaMarkers = []; // 休息区内停车超过 10 分钟的小圆圈「休」标志

  var idx = 0;
  var playing = false;
  var rate = 8; // 回放默认 8 倍速
  var timer = null;
  var fileID = 0;
  var loadedFileID = 0;      // 当前 points 所属的轨迹文件（0 表示尚未加载完成）
  var mapReady = false;
  var pendingCallbacks = [];

  // 轨迹回放统一使用服务端清洗后的数据，界面不体现清洗过程。
  var cleanPoints = [];
  var cleanMap = null;

  // 道路吸附：drawPath 是当前实际绘制的路径（吸附后的 GCJ-02 或直线连线），
  // snapIndex[j] 把轨迹点 j 映射到 drawPath 上的索引，供回放定位使用。
  var snapOn = true;
  var snapPath = null;
  var snapIndex = null;
  var snapDiag = null;
  var snapCache = {};
  var drawPath = [];
  var loadSeq = 0;
  var trackGpsDistance = 0; // 导入时按 GPS 累计的里程，无里程表数据时作为回放里程的回退值

  // 时间-速度曲线：横轴与回放进度共用同一时间轴
  // 长时间零速/低速段在轴上压缩（断开），chartAxis 为压缩后的单调轴时间
  var chartTimes = null;
  var chartT0 = 0;
  var chartT1 = 0;
  var chartAxis = null;
  var chartAxisTotal = 0;
  var chartGaps = [];
  var dayGroups = [];        // 按本地日期分组：每日采样点（已剔除全天静止日）
  var currentDayKey = null;  // 当前回放点所属日期（图表只画当天）
  var trackDayStartMs = NaN; // 轨迹日期范围首日 00:00（用于 X / N 天数计算）
  var trackDayTotal = 0;     // 轨迹日期范围总天数
  var restDayKeys = {};      // 全天速度为零、被图表跳过的日期
  var hasRestDays = false;
  // 时间-速度图配置（来自设置页，localStorage 持久化）
  var trackSettings = { dayStartMin: 6 * 60, dayEndMin: 18 * 60, speedLimit: 100 };
  var MAP_STYLE = 'amap://styles/whitesmoke'; // 统一底图样式（远山黛）
  var FOLLOW_OCC_PAD = 12;         // 遮挡判定：遮挡物边界外扩像素，避免车辆贴边被盖住
  var followPans = 0;
  var carLabelKey = '';            // 车辆文字缓存，避免每帧重建 DOM
  var dayAxis = null;        // 当前日采样点的压缩轴（相对当天起点）
  var dayAxisTotal = 0;
  var dayGaps = [];          // 当前日内的低速断开段
  var dayPosOfIndex = {};    // 全局点索引 -> 当天组内序号
  // 速度图横向缩放（仅 x 轴）：当前可见区间为当天压缩轴的 [chartViewStart, chartViewStart+chartViewSpan]
  var CHART_MAX_ZOOM = 64;
  var chartViewStart = 0;
  var chartViewSpan = 1;
  var ctrlKeyHeld = false; // 是否按住 Ctrl/Meta（放大后配合拖动平移时间轴）
  var prevDayLine = { line: null }; // 地图：当前日之前的轨迹（浅红）
  var todayLine = { line: null };   // 地图：当前日未走过的轨迹（深灰）
  var coloredRange = null;          // 分色折线缓存签名

  var GAP_SPEED = 2;               // km/h，低于等于该速度视为停车/极低速
  var GAP_MIN_MS = 20 * 60 * 1000; // 持续超过 20 分钟才压缩
  var GAP_BRIDGE_MS = 3 * 60 * 1000; // 低速点之间容许的短暂动车间隙
  var GAP_AXIS_MS = 90 * 1000;     // 压缩段在轴上至少保留的宽度（真实毫秒）
  var restStops = [];              // 长时休息点（同一位置多次休息合并）
  var REST_STOP_MS = 2 * 60 * 60 * 1000; // 连续零速超过 2 小时视为休息
  var REST_CLUSTER_M = 500;        // 相距 500 米内的休息视为同一个休息点
  var REST_ENDPOINT_M = 500;       // 距起点或终点 500 米内的休息不显示标志
  var restAreaStops = [];          // 休息区内连续零速超过 10 分钟的停车点
  var AREA_REST_MIN_MS = 10 * 60 * 1000; // 休息区内停车超过 10 分钟标注小圆圈休
  var REST_AREA_RE = /服务区|停车区|休息区/; // 地址包含这些关键词视为位于休息区
  var chartYMax = 100;
  // 曲线纵向留白（百分比），避免 0/max 速度时圆点和气泡贴边被裁切
  var CHART_Y_TOP = 8;
  var CHART_Y_BOTTOM = 94;

  function $(id) { return document.getElementById(id); }

  function init() {
    fileID = Number(window.haulTrackFileID) || 0;
    if (typeof AMap === 'undefined') {
      var fb = $('track-map-fallback');
      if (fb) fb.hidden = false;
      return;
    }
    bindControls();
    bindChartScrub();
    bindDayNav();
    bindSnapToggle();
    try { snapOn = localStorage.getItem('haul.trackSnap') !== '0'; } catch (e) {}
    loadTrackSettings();
    // 先取数据算出视野，再用正确的中心/缩放创建地图：
    // 避免"先建图再 setZoomAndCenter"触发二次瓦片加载（无头环境下常来不及渲染，底图空白）
    if (fileID > 0) load(fileID);
  }

  // 用给定视野创建地图（仅首次）
  // createdView 记录创建时使用的视野：首屏无需再 setZoomAndCenter，
  // 否则会触发二次瓦片加载，与首次加载竞争导致底图空白。
  var createdView = null;
  function ensureMap(view) {
    if (map) return;
    createdView = view;
    map = new AMap.Map('track-amap', {
      zoom: view.zoom,
      center: [view.centerLng, view.centerLat],
      mapStyle: MAP_STYLE,
      viewMode: '2D',
      resizeEnable: true
    });
    function flushReady() {
      if (mapReady) return;
      mapReady = true;
      var cbs = pendingCallbacks;
      pendingCallbacks = [];
      cbs.forEach(function (fn) { try { fn(); } catch (e) { console.warn(e); } });
    }
    map.on('complete', flushReady);
    // 瓦片网络异常时 complete 可能迟迟不触发，兜底放行渲染
    setTimeout(flushReady, 2500);
    // 样式请求失败时高德会保留默认样式/空白底图；稍后校验并重试，避免必须手动刷新
    setTimeout(verifyMapStyle, 4500);
  }

  // 底图样式兜底：读取资源计时确认 getMergedStyleData 是否成功，失败则重新应用样式（最多重试 2 次）
  var styleRetries = 0;
  function verifyMapStyle() {
    if (!map || styleRetries >= 2) return;
    var ok = null;
    try {
      var entries = performance.getEntriesByType ? performance.getEntriesByType('resource') : [];
      for (var i = 0; i < entries.length; i++) {
        var en = entries[i];
        if (!en.name || en.name.indexOf('getMergedStyleData') < 0) continue;
        if (en.responseStatus === undefined) { ok = true; break; } // 旧浏览器拿不到状态码，不做判断
        if (en.responseStatus === 200) { ok = true; break; }
      }
    } catch (e) { ok = true; }
    if (ok === true) return;
    styleRetries++;
    try { if (map.setMapStyle) map.setMapStyle(MAP_STYLE); } catch (e) {}
    setTimeout(verifyMapStyle, 3500);
  }

  function bindControls() {
    var zi = $('track-zoom-in'), zo = $('track-zoom-out'), fit = $('track-fit');
    if (zi) zi.addEventListener('click', function () { if (map) map.zoomIn(); });
    if (zo) zo.addEventListener('click', function () { if (map) map.zoomOut(); });
    if (fit) fit.addEventListener('click', fitBounds);

    var tg = $('tp-toggle');
    if (tg) tg.addEventListener('click', function () { playing ? pause() : play(); });

    var range = $('tp-range');
    if (range) {
      range.addEventListener('input', function () {
        pause();
        seekByTimeFraction(Number(range.value) / 1000);
      });
    }
  }

  // 时间轴辅助：解析 "YYYY-MM-DD HH:mm:ss" 为毫秒时间戳
  function parseTimeMs(t) {
    if (!t) return NaN;
    var m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})/.exec(t);
    if (m) return new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime();
    return Date.parse(String(t).replace(/-/g, '/'));
  }

  // 找低速游程：容许 <=3 分钟的短暂高速间隙，避免停车被零星动车切断
  // items: [{ms, speed}]，时间须单调
  function findSlowRuns(items) {
    var runs = [], cur = null;
    function close() {
      if (cur && cur.b > cur.a && items[cur.b].ms - items[cur.a].ms >= GAP_MIN_MS) runs.push(cur);
      cur = null;
    }
    for (var i = 0; i < items.length; i++) {
      if ((Number(items[i].speed) || 0) <= GAP_SPEED) {
        // 连续低速点无论采样间隔多大都并入同段；只有中间夹了高速点时才用
        // GAP_BRIDGE_MS 判断是否把短暂动车桥接进同一停车段
        if (!cur) cur = { a: i, b: i, lastSlow: i };
        else if (i === cur.lastSlow + 1 || items[i].ms - items[cur.lastSlow].ms <= GAP_BRIDGE_MS) {
          cur.b = i; cur.lastSlow = i;
        } else { close(); cur = { a: i, b: i, lastSlow: i }; }
      }
    }
    close();
    return runs;
  }

  // 压缩轴：正常段保留真实时间，低速游程整体压缩为短区间；
  // 返回 {axis,total,gaps}，axis 单调递增，便于索引 <-> 进度二分查找
  // items: [{ms, speed}]，时间须单调
  function buildCompressedAxis(items) {
    var n = items.length;
    if (!n) return { axis: [], total: 0, gaps: [] };
    var realTotal = items[n - 1].ms - items[0].ms;
    var runs = findSlowRuns(items);
    if (!runs.length || !(realTotal > 0)) {
      var plain = new Array(n);
      for (var p = 0; p < n; p++) plain[p] = items[p].ms - items[0].ms;
      return { axis: plain, total: realTotal, gaps: [] };
    }
    var desired = Math.max(GAP_AXIS_MS, realTotal * 0.012);
    var budget = (realTotal * 0.35) / runs.length; // 压缩段总宽不超过 35%
    var flags = new Uint8Array(n), ratios = new Array(n);
    runs.forEach(function (run) {
      var real = items[run.b].ms - items[run.a].ms;
      var axisDur = Math.min(real, Math.min(desired, budget));
      var ratio = real > 0 ? axisDur / real : 1;
      for (var i = run.a; i <= run.b; i++) { flags[i] = 1; ratios[i] = ratio; }
    });
    var axis = new Array(n);
    axis[0] = 0;
    for (var i = 1; i < n; i++) {
      var step = items[i].ms - items[i - 1].ms;
      if (flags[i - 1] && flags[i]) step *= ratios[i];
      axis[i] = axis[i - 1] + (step > 0 ? step : 0);
    }
    var total = axis[n - 1];
    var gaps = runs.map(function (run) {
      return { s: axis[run.a] / total, e: axis[run.b] / total, realMs: items[run.b].ms - items[run.a].ms };
    });
    return { axis: axis, total: total, gaps: gaps };
  }

  // 采样点索引 -> 进度 0..1（压缩时间轴；时间非单调时退化为按索引比例）
  function timeFracOfIndex(j) {
    var n = points.length;
    if (n <= 1) return 0;
    if (!chartAxis || chartAxis.length !== n || !(chartAxisTotal > 0)) return j / (n - 1);
    if (j <= 0) return 0;
    if (j >= n - 1) return 1;
    return Math.max(0, Math.min(1, (chartAxis[j] - chartAxis[0]) / chartAxisTotal));
  }

  // 进度 0..1（压缩轴）-> 最近的回放采样点索引
  function indexAtTimeFrac(frac) {
    var n = points.length;
    if (n <= 1) return 0;
    frac = Math.max(0, Math.min(1, Number(frac) || 0));
    if (!chartAxis || chartAxis.length !== n || !(chartAxisTotal > 0)) return Math.round(frac * (n - 1));
    var target = chartAxis[0] + frac * chartAxisTotal;
    var lo = 0, hi = n - 1;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (chartAxis[mid] < target) lo = mid + 1; else hi = mid;
    }
    if (lo > 0 && Math.abs(chartAxis[lo - 1] - target) <= Math.abs(chartAxis[lo] - target)) lo = lo - 1;
    return lo;
  }

  function seekByTimeFraction(frac) {
    if (!points.length) return;
    seek(indexAtTimeFrac(frac));
  }

  // 曲线区域：滚轮缩放时间轴；点击/拖动定位回放；放大后按住 Ctrl 拖动平移（移动轨迹位置）
  function bindChartScrub() {
    var plot = $('tp-chart-plot');
    if (!plot) return;
    var dragging = false, panning = false, panStartX = 0, panStartView = 0;
    function fracOf(e) {
      var r = plot.getBoundingClientRect();
      if (!r.width) return 0;
      return Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
    }
    function seekAtViewFrac(v) {
      pause();
      seekByDayFraction(viewFracToDay(v));
    }
    plot.addEventListener('pointerdown', function (e) {
      if (!points.length) return;
      if (e.button != null && e.button !== 0) return;
      dragging = true;
      panning = false;
      panStartView = chartViewStart;
      try { plot.setPointerCapture(e.pointerId); } catch (err) {}
      // 放大状态下按住 Ctrl 拖动 = 平移视图，不改变回放位置；其余情况按下即定位并连续拖动定位
      if (!(chartViewZoomed() && (isPanModifier(e) || ctrlKeyHeld))) seekAtViewFrac(fracOf(e));
      e.preventDefault();
    });
    plot.addEventListener('pointermove', function (e) {
      if (!dragging) return;
      if (chartViewZoomed() && (panning || isPanModifier(e) || ctrlKeyHeld)) {
        if (!panning) {
          panning = true;
          panStartX = e.clientX;
          panStartView = chartViewStart;
          pause();
          plot.classList.add('panning');
        }
        var r = plot.getBoundingClientRect();
        if (!r.width) return;
        chartViewStart = panStartView - ((e.clientX - panStartX) / r.width) * chartViewSpan;
        clampChartView();
        drawCurrentDayChart();
        updateChartPlayhead(timeFracOfIndex(idx));
        return;
      }
      seekAtViewFrac(fracOf(e));
    });
    function endDrag(e) {
      if (!dragging) return;
      dragging = false;
      panning = false;
      plot.classList.remove('panning');
      try { plot.releasePointerCapture(e.pointerId); } catch (err) {}
    }
    plot.addEventListener('pointerup', endDrag);
    plot.addEventListener('pointercancel', endDrag);
    // Ctrl 按下/松开时切换抓手光标
    function syncModifierState(e) {
      ctrlKeyHeld = isPanModifier(e);
      var zoomed = chartViewZoomed();
      plot.classList.toggle('pan-ready', ctrlKeyHeld && zoomed);
    }
    window.addEventListener('keydown', syncModifierState);
    window.addEventListener('keyup', syncModifierState);
    window.addEventListener('blur', function () {
      ctrlKeyHeld = false;
      plot.classList.remove('pan-ready');
    });
    // 缩放倍数角标：点击恢复全天；阻止冒泡避免触发拖动/定位
    var zbtn = $('tp-chart-zoom');
    if (zbtn) {
      zbtn.addEventListener('pointerdown', function (e) { e.stopPropagation(); });
      zbtn.addEventListener('click', function (e) {
        e.stopPropagation();
        if (!chartViewZoomed()) return;
        resetChartView();
        drawCurrentDayChart();
        updateChartPlayhead(timeFracOfIndex(idx));
      });
    }
    // 鼠标滚轮：以指针位置为锚点缩放 x 轴（rAF 合并高频事件）
    var wheelAccum = 0, wheelFrac = 0.5, wheelRaf = 0;
    plot.addEventListener('wheel', function (e) {
      if (!points.length || !currentDayGroup()) return;
      e.preventDefault();
      var dy = e.deltaY || e.deltaX || 0;
      if (e.deltaMode === 1) dy *= 16;
      else if (e.deltaMode === 2) dy *= 100;
      if (!dy) return;
      wheelFrac = fracOf(e);
      wheelAccum += dy;
      if (wheelRaf) return;
      wheelRaf = (window.requestAnimationFrame || function (fn) { return setTimeout(fn, 16); })(function () {
        wheelRaf = 0;
        var delta = wheelAccum;
        wheelAccum = 0;
        if (delta > 220) delta = 220;
        if (delta < -220) delta = -220;
        zoomChartAt(wheelFrac, Math.exp(-delta * 0.002));
      });
    }, { passive: false });
  }

  function fmtAxisTime(ms, withDate, withSeconds) {
    var d = new Date(ms);
    function p(v) { return (v < 10 ? '0' : '') + v; }
    var hm = p(d.getHours()) + ':' + p(d.getMinutes());
    if (withSeconds) hm += ':' + p(d.getSeconds());
    return withDate ? p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + hm : hm;
  }

  function niceSpeedMax(v) {
    v = Math.max(0, Number(v) || 0) * 1.06;
    var steps = [10, 20, 30, 40, 50, 60, 80, 100, 120, 150, 200, 250, 300, 400, 500];
    for (var i = 0; i < steps.length; i++) if (steps[i] >= v) return steps[i];
    return Math.ceil(v / 100) * 100;
  }

  // ---- 按天叠加视图：横轴固定为当天 00:00~24:00 ----
  function dayStartOf(ms) {
    var d = new Date(ms);
    return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  }
  function dayKeyOf(ms) {
    var d = new Date(ms);
    function p(v) { return (v < 10 ? '0' : '') + v; }
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate());
  }
  function timeOfIndex(i) {
    var ms = chartTimes && chartTimes.length === points.length ? chartTimes[i] : NaN;
    return isNaN(ms) ? parseTimeMs(points[i] && points[i].t) : ms;
  }
  // 全局点索引 -> 当前日压缩轴进度 0..1
  function dayFracOfIndex(i) {
    var g = currentDayGroup();
    if (!g || !g.items.length) return 0;
    var pos = dayPosOfIndex[i];
    if (pos == null) {
      pos = 0;
      var bd = Infinity;
      for (var k = 0; k < g.items.length; k++) {
        var d = Math.abs(g.items[k].i - i);
        if (d < bd) { bd = d; pos = k; }
      }
    }
    if (dayAxis && dayAxis.length === g.items.length && dayAxisTotal > 0) {
      return clamp01(dayAxis[pos] / dayAxisTotal);
    }
    return g.items.length > 1 ? pos / (g.items.length - 1) : 0;
  }
  // 判断零速段是否位于休息区（服务区/停车区/休息区）：检查起、中、末点的地址
  function runInRestArea(startIdx, endIdx) {
    var cands = [startIdx, Math.floor((startIdx + endIdx) / 2), endIdx];
    for (var k = 0; k < cands.length; k++) {
      var p = points[cands[k]];
      if (p && REST_AREA_RE.test(String(p.addr || ''))) return true;
    }
    return false;
  }

  // 把零速段按 500m 聚类；target 为输出数组，same 为同位置合并回调说明
  function clusterRestRuns(raw, target) {
    raw.forEach(function (s) {
      var near = null;
      for (var k = 0; k < target.length; k++) {
        var c = target[k];
        var dy = (s.lat - c.lat) * 111320;
        var dx = (s.lng - c.lng) * 111320 * Math.cos(c.lat * Math.PI / 180);
        if (Math.sqrt(dx * dx + dy * dy) <= REST_CLUSTER_M) { near = c; break; }
      }
      if (near) {
        near.count++;
        near.totalMs += s.durationMs;
        if (s.durationMs > near.maxMs) near.maxMs = s.durationMs;
        near.periods.push(s);
      } else {
        target.push({
          lng: s.lng, lat: s.lat, count: 1,
          totalMs: s.durationMs, maxMs: s.durationMs, periods: [s]
        });
      }
    });
  }

  // 提取连续零速段：
  //  - 超过 2 小时：长时休息点（气泡显示 ① 路程）
  //  - 超过 10 分钟且位于休息区：小圆圈「休」标注
  // 两种情况都按 500m 聚类合并
  function buildRestStops() {
    restStops = [];
    restAreaStops = [];
    if (!points.length) return;
    var raw = [];
    var rawArea = [];
    var runStart = -1, runEnd = -1, runStartMs = 0, runEndMs = 0;
    function closeRun() {
      if (runStart < 0) return;
      var dur = runEndMs - runStartMs;
      var lng = Number(points[runStart].lng), lat = Number(points[runStart].lat);
      var addr = String(points[runStart].addr || '');
      if (dur > REST_STOP_MS) {
        raw.push({
          index: runStart, endIndex: runEnd,
          startMs: runStartMs, endMs: runEndMs, durationMs: dur,
          lng: lng, lat: lat, address: addr
        });
      } else if (dur > AREA_REST_MIN_MS && runInRestArea(runStart, runEnd)) {
        rawArea.push({
          index: runStart, endIndex: runEnd,
          startMs: runStartMs, endMs: runEndMs, durationMs: dur,
          lng: lng, lat: lat, address: addr
        });
      }
      runStart = -1;
    }
    for (var i = 0; i < points.length; i++) {
      var p = points[i];
      var ms = parseTimeMs(p.t);
      var sp = Number(p.speed) || 0;
      if (!isNaN(ms) && sp === 0) {
        if (runStart < 0) { runStart = i; runStartMs = ms; }
        runEnd = i; runEndMs = ms;
      } else {
        closeRun();
      }
    }
    closeRun();

    clusterRestRuns(raw, restStops);
    clusterRestRuns(rawArea, restAreaStops);
  }

  // 顶栏行程摘要的休息次数：与地图上标注的长时休息点一致（不含起终点 500m 内）
  function updateTripRest() {
    var el = $('ts-rest');
    if (!el) return;
    if (!points.length) { el.textContent = '—'; return; }
    var s = points[0], e = points[points.length - 1], n = 0;
    restStops.forEach(function (c) {
      if (s && e && (restDistM(c, s) <= REST_ENDPOINT_M || restDistM(c, e) <= REST_ENDPOINT_M)) return;
      n++;
    });
    el.textContent = String(n);
  }

  // htmx 刷新顶栏摘要后，把已加载轨迹的休息次数补回（避免占位符）
  document.addEventListener('htmx:afterSwap', function (ev) {
    var t = ev.target;
    if (!t || t.id !== 'track-detail') return;
    if (points.length && loadedFileID && loadedFileID === fileID) updateTripRest();
  });

  function buildDayGroups() {
    dayGroups = [];
    restDayKeys = {};
    hasRestDays = false;
    trackDayStartMs = NaN;
    trackDayTotal = 0;
    if (!chartTimes || chartTimes.length !== points.length) return;
    var map = {};
    for (var i = 0; i < points.length; i++) {
      var ms = chartTimes[i];
      if (isNaN(ms)) continue;
      var key = dayKeyOf(ms);
      if (!map[key]) map[key] = { key: key, start: dayStartOf(ms), items: [] };
      map[key].items.push({ i: i, ms: ms, speed: Number(points[i].speed) || 0 });
    }
    var all = Object.keys(map).map(function (k) { return map[k]; })
      .sort(function (a, b) { return a.start - b.start; });
    if (all.length) {
      trackDayStartMs = all[0].start;
      trackDayTotal = Math.round((all[all.length - 1].start - all[0].start) / 86400000) + 1;
    }
    // 全天速度为零（或全程极低）的日期不参与图表，并跳到下一个有速度的日期
    all.forEach(function (g) {
      var moving = 0;
      g.items.forEach(function (it) { if (it.speed > GAP_SPEED) moving++; });
      if (!moving) { restDayKeys[g.key] = true; return; }
      dayGroups.push(g);
    });
    // 全部静止时无"下一个有速度的日期"可跳，保留全部天显示贴底直线，避免图表完全空白
    if (!dayGroups.length) {
      dayGroups = all;
      restDayKeys = {};
    }
    hasRestDays = Object.keys(restDayKeys).length > 0;
  }

  // 索引所属的"有效日"：静止日跳过，取其后第一个有速度的日期
  function activeDayKeyFor(i) {
    var ms = timeOfIndex(i);
    if (isNaN(ms) || !dayGroups.length) return dayGroups.length ? dayGroups[0].key : null;
    var key = dayKeyOf(ms);
    if (!restDayKeys[key]) return key;
    for (var k = 0; k < dayGroups.length; k++) {
      if (dayGroups[k].start > ms) return dayGroups[k].key;
    }
    return dayGroups[dayGroups.length - 1].key; // 尾部静止日回退到最后一个有效日
  }
  // 索引落在静止日时，定位到其后（或之前）第一个有效日的首个/末个点
  function nextActiveIndex(i) {
    if (!hasRestDays || !points.length) return i;
    if (i < 0) i = 0;
    if (i >= points.length) i = points.length - 1;
    var ms = timeOfIndex(i);
    var key = dayKeyOf(ms);
    if (!restDayKeys[key]) return i;
    for (var k = 0; k < dayGroups.length; k++) {
      if (dayGroups[k].key === key) return dayGroups[k].items[0].i;
      if (dayGroups[k].start > ms) return dayGroups[k].items[0].i;
    }
    // 末尾静止日（最后有效日之后的全天零速）：定位到最后有效日的末点，
    // 避免回放跳回该有效日开头形成反复播放
    var lastG = dayGroups.length ? dayGroups[dayGroups.length - 1] : null;
    if (lastG && lastG.items.length) {
      var lastIdx = lastG.items[lastG.items.length - 1].i;
      if (lastIdx < i) return lastIdx;
    }
    return i;
  }
  // 回放是否已到终点（含末尾静止日的情况）
  function atPlaybackEnd() {
    if (!points.length) return true;
    if (idx >= points.length - 1) return true;
    return nextActiveIndex(idx + 1) <= idx;
  }
  function currentDayGroup() {
    for (var k = 0; k < dayGroups.length; k++) {
      if (dayGroups[k].key === currentDayKey) return dayGroups[k];
    }
    return null;
  }
  function clamp01(v) { return Math.max(0, Math.min(1, Number(v) || 0)); }
  function chartViewZoomed() { return chartViewSpan < 0.9999; }
  function dayFracToView(f) { return (f - chartViewStart) / chartViewSpan; }
  function viewFracToDay(v) { return chartViewStart + v * chartViewSpan; }
  function clampChartView() {
    if (!(chartViewSpan > 0) || chartViewSpan >= 1) { chartViewSpan = 1; chartViewStart = 0; return; }
    if (chartViewSpan < 1 / CHART_MAX_ZOOM) chartViewSpan = 1 / CHART_MAX_ZOOM;
    var maxStart = 1 - chartViewSpan;
    if (chartViewStart < 0) chartViewStart = 0;
    if (chartViewStart > maxStart) chartViewStart = maxStart;
  }
  function resetChartView() {
    chartViewStart = 0;
    chartViewSpan = 1;
    syncChartZoomUI();
  }
  function isPanModifier(e) { return !!(e && (e.ctrlKey || e.metaKey)); }
  function syncChartZoomUI() {
    var plot = $('tp-chart-plot'), btn = $('tp-chart-zoom');
    var zoomed = chartViewZoomed();
    if (plot) {
      plot.classList.toggle('zoomed', zoomed);
      plot.classList.toggle('pan-ready', zoomed && ctrlKeyHeld);
    }
    if (btn) {
      if (zoomed) {
        var z = 1 / chartViewSpan;
        btn.hidden = false;
        btn.textContent = (z >= 10 ? z.toFixed(0) : z.toFixed(1)) + '×';
        btn.title = '时间轴已放大 ' + z.toFixed(1) + '×；按住 Ctrl 拖动平移，点击恢复全天显示';
      } else {
        btn.hidden = true;
        btn.textContent = '';
      }
    }
  }
  // 以鼠标在绘图区的横向比例 viewFrac 为锚点缩放 x 轴（滚轮向上放大）
  function zoomChartAt(viewFrac, factor) {
    viewFrac = clamp01(viewFrac);
    var oldSpan = chartViewSpan;
    var newSpan = oldSpan / factor;
    if (newSpan > 1) newSpan = 1;
    if (newSpan < 1 / CHART_MAX_ZOOM) newSpan = 1 / CHART_MAX_ZOOM;
    if (newSpan > 0.9999) newSpan = 1;
    var anchorDay = chartViewStart + viewFrac * oldSpan;
    var nextStart = anchorDay - viewFrac * newSpan;
    chartViewSpan = newSpan;
    chartViewStart = nextStart;
    clampChartView();
    syncChartZoomUI();
    drawCurrentDayChart();
    updateChartPlayhead(timeFracOfIndex(idx));
  }

  // 读取设置页持久化的轨迹回放配置（缺省 6:00~18:00 / 100km/h）
  function loadTrackSettings() {
    function hhmm(v, d) {
      var m = /^(\d{1,2}):(\d{2})$/.exec(v || '');
      if (!m) return d;
      var min = (+m[1]) * 60 + (+m[2]);
      return Math.max(0, Math.min(1439, min));
    }
    try {
      trackSettings.dayStartMin = hhmm(localStorage.getItem('haul.track.dayStart'), 6 * 60);
      trackSettings.dayEndMin = hhmm(localStorage.getItem('haul.track.dayEnd'), 18 * 60);
      var lim = Number(localStorage.getItem('haul.track.speedLimit'));
      trackSettings.speedLimit = lim > 0 ? lim : 100;
    } catch (e) {
      trackSettings = { dayStartMin: 6 * 60, dayEndMin: 18 * 60, speedLimit: 100 };
    }
  }
  function appendBand(host, a, b, cls) {
    if (b - a <= 0.001) return;
    var r = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
    r.setAttribute('x', (a * 100).toFixed(2));
    r.setAttribute('y', '0');
    r.setAttribute('width', ((b - a) * 100).toFixed(2));
    r.setAttribute('height', '100');
    r.setAttribute('class', cls);
    host.appendChild(r);
  }
  // 昼夜背景：沿压缩轴等分采样真实时刻，合并相邻同状态段为矩形
  function drawDayNightBands(g) {
    var host = $('tp-chart-bands');
    if (!host) return;
    while (host.firstChild) host.removeChild(host.firstChild);
    if (!g || !g.items.length) return;
    var S = trackSettings.dayStartMin, E = trackSettings.dayEndMin;
    var daySpan = ((E - S) + 1440) % 1440; // 白天时长（分钟），支持跨午夜
    function isDay(ms) {
      var d = new Date(ms);
      var m = d.getHours() * 60 + d.getMinutes();
      return ((m - S) + 1440) % 1440 < daySpan;
    }
    var SEG = 320, prev = null, segStart = 0;
    for (var k = 0; k <= SEG; k++) {
      var f = k / SEG;
      // 先在当前缩放的可见区间内采样，再映射回当天压缩轴查状态
      var pos = indexAtDayFraction(viewFracToDay(f));
      var it = g.items[Math.max(0, Math.min(g.items.length - 1, pos))];
      var day = isDay(it.ms);
      if (prev === null) { prev = day; segStart = 0; }
      else if (day !== prev) {
        appendBand(host, segStart, f, prev ? 'tp-band-day' : 'tp-band-night');
        segStart = f; prev = day;
      }
    }
    appendBand(host, segStart, 1, prev ? 'tp-band-day' : 'tp-band-night');
  }
  // 超速阈值虚线（超过当天 y 轴上限则不画）
  function drawSpeedLimit() {
    var g = $('tp-chart-limit-line'), lab = $('tp-chart-limit-label');
    if (g) while (g.firstChild) g.removeChild(g.firstChild);
    if (lab) { lab.textContent = ''; lab.style.display = 'none'; }
    var lim = trackSettings.speedLimit;
    if (!(lim > 0) || !(chartYMax > 0) || lim > chartYMax) return;
    var y = CHART_Y_BOTTOM - (lim / chartYMax) * (CHART_Y_BOTTOM - CHART_Y_TOP);
    if (g) {
      var line = document.createElementNS('http://www.w3.org/2000/svg', 'line');
      line.setAttribute('x1', '0'); line.setAttribute('x2', '100');
      line.setAttribute('y1', y.toFixed(2)); line.setAttribute('y2', y.toFixed(2));
      g.appendChild(line);
    }
    if (lab) {
      lab.textContent = '超速 ' + Math.round(lim);
      lab.style.top = y.toFixed(2) + '%';
      lab.style.display = '';
      lab.classList.toggle('flip', y < 20);
    }
  }
  // 某日速度折线在可见区间 [vStart, vEnd]（当天压缩轴进度）内的投影；
  // 抽稀到 <=800 顶点，并合并共线/重复顶点（避免 Chromium GPU 光栅化崩溃）。
  // 放大后只对可见范围重新采样，细节更密；两端各多取一个点保证线条延伸到视口边缘。
  function dayPathView(items, axis, total, vStart, vEnd) {
    var n = items.length;
    if (!n) return null;
    var span = vEnd - vStart;
    if (!(span > 0)) return null;
    function fracAt(k) {
      return total > 0 ? clamp01(axis[k] / total) : (n > 1 ? k / (n - 1) : 0);
    }
    var a = 0, b = n - 1;
    if (total > 0 && axis && axis.length === n) {
      var t0 = vStart * total, t1 = vEnd * total;
      var lo = 0, hi = n - 1;
      while (lo < hi) {
        var mid = (lo + hi) >> 1;
        if (axis[mid] < t0) lo = mid + 1; else hi = mid;
      }
      a = Math.max(0, lo - 1);
      lo = 0; hi = n - 1;
      while (lo < hi) {
        var m2 = (lo + hi + 1) >> 1;
        if (axis[m2] <= t1) lo = m2; else hi = m2 - 1;
      }
      b = Math.min(n - 1, lo + 1);
    }
    if (b < a) { var tmp = a; a = b; b = tmp; }
    var stride = Math.max(1, Math.ceil((b - a + 1) / 800));
    var raw = [];
    function addPoint(k) {
      var f = fracAt(k);
      var it = items[k];
      var x = Number((((f - vStart) / span) * 100).toFixed(3));
      var v = Math.max(0, Math.min(chartYMax, Number(it.speed) || 0));
      var y = Number((CHART_Y_BOTTOM - (v / chartYMax) * (CHART_Y_BOTTOM - CHART_Y_TOP)).toFixed(2));
      var prev = raw[raw.length - 1];
      if (prev && prev[0] === x && prev[1] === y) return; // 相同坐标只留一个
      raw.push([x, y]);
    }
    for (var k = a; k <= b; k += stride) addPoint(k);
    if ((b - a) % stride !== 0) addPoint(b);
    var pts = [];
    for (var i = 0; i < raw.length; i++) {
      if (i > 0 && i < raw.length - 1) {
        var pa = pts[pts.length - 1], pb = raw[i], pc = raw[i + 1];
        var cross = (pb[0] - pa[0]) * (pc[1] - pa[1]) - (pb[1] - pa[1]) * (pc[0] - pa[0]);
        if (Math.abs(cross) < 1e-6) continue; // 共线中间点丢弃
      }
      pts.push(raw[i]);
    }
    if (!pts.length) return null;
    var d = pts.map(function (p, idx) {
      return (idx ? 'L' : 'M') + p[0].toFixed(3) + ',' + p[1].toFixed(2);
    }).join('');
    return { d: d, firstX: pts[0][0], lastX: pts[pts.length - 1][0] };
  }
  // 当前日完整曲线用独立 path（淡红），已驶过部分仍由 clip 裁出品牌红
  function ensureCurrentPath() {
    var el = $('tp-chart-current-line');
    if (el) return el;
    var svg = $('tp-chart-svg'), g = $('tp-chart-passed');
    if (!svg) return null;
    ensureCurrentArea();
    el = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    el.id = 'tp-chart-current-line';
    el.setAttribute('class', 'tp-line-current');
    svg.insertBefore(el, g);
    return el;
  }
  function ensureCurrentArea() {
    var el = $('tp-chart-current-area');
    if (el) return el;
    var svg = $('tp-chart-svg'), g = $('tp-chart-passed');
    if (!svg) return null;
    el = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    el.id = 'tp-chart-current-area';
    el.setAttribute('class', 'tp-area-current');
    svg.insertBefore(el, g);
    return el;
  }
  // 只画当前日曲线：整条淡红 + 已驶过部分由 clip 裁出品牌红，横轴=当天压缩轴
  function drawCurrentDayChart() {
    var g = currentDayGroup();
    ['tp-chart-full-line', 'tp-chart-full-area', 'tp-chart-current-line',
      'tp-chart-current-area', 'tp-chart-passed-line', 'tp-chart-passed-area'].forEach(function (id) {
      setChartPath(id, '');
    });
    dayAxis = null; dayAxisTotal = 0; dayGaps = []; dayPosOfIndex = {};
    drawDayNightBands(null);
    drawSpeedLimit();
    if (!g || !g.items.length) { updateDayArrows(); return; }
    ensureCurrentPath();

    var ax = buildCompressedAxis(g.items);
    dayAxis = ax.axis; dayAxisTotal = ax.total; dayGaps = ax.gaps;
    g.items.forEach(function (it, pos) { dayPosOfIndex[it.i] = pos; });

    var maxSp = 0;
    g.items.forEach(function (it) { if (it.speed > maxSp) maxSp = it.speed; });
    chartYMax = niceSpeedMax(maxSp);
    var yMaxEl = $('tp-yl-max'), yMidEl = $('tp-yl-mid');
    if (yMaxEl) yMaxEl.textContent = String(chartYMax);
    if (yMidEl) yMidEl.textContent = String(chartYMax / 2);

    drawDayNightBands(g);
    drawSpeedLimit();

    var d = dayPathView(g.items, dayAxis, dayAxisTotal, chartViewStart, chartViewStart + chartViewSpan);
    var area = d ? d.d + 'L' + d.lastX + ',' + CHART_Y_BOTTOM + 'L' + d.firstX + ',' + CHART_Y_BOTTOM + 'Z' : '';
    setChartPath('tp-chart-current-line', d ? d.d : '');
    setChartPath('tp-chart-current-area', area);
    setChartPath('tp-chart-passed-line', d ? d.d : '');
    setChartPath('tp-chart-passed-area', area);

    // x 轴：按可见区间等分取真实时刻；放大到分钟级时显示秒
    var xl = $('tp-chart-xlabels');
    if (xl) {
      xl.innerHTML = '';
      var withSec = false;
      if (chartViewZoomed()) {
        var tA = msAtDayFraction(chartViewStart);
        var tB = msAtDayFraction(chartViewStart + chartViewSpan);
        if (isFinite(tA) && isFinite(tB)) {
          withSec = Math.abs(tB - tA) <= 15 * 60 * 1000;
        }
      }
      for (var k = 0; k < 5; k++) {
        var tickMs = msAtDayFraction(viewFracToDay(k / 4));
        var span = document.createElement('span');
        span.textContent = isFinite(tickMs) ? fmtAxisTime(tickMs, false, withSec) : '—';
        xl.appendChild(span);
      }
    }

    // 当天内低速断开标记（映射到当前可见区间，超出视口的裁掉）
    var gapsEl = ensureGapsHost();
    if (gapsEl) {
      gapsEl.innerHTML = '';
      dayGaps.forEach(function (gp) {
        var vs = dayFracToView(gp.s), ve = dayFracToView(gp.e);
        if (ve <= 0 || vs >= 1) return;
        vs = Math.max(0, vs); ve = Math.min(1, ve);
        var w = ve - vs;
        if (w <= 0 || w >= 0.55) return;
        var mark = document.createElement('div');
        mark.className = 'tp-chart-gap';
        mark.style.left = (vs * 100).toFixed(2) + '%';
        mark.style.width = Math.max(0.5, w * 100).toFixed(2) + '%';
        mark.title = '时间断开：' + Math.round(gp.realMs / 60000) + ' 分钟低速已压缩';
        gapsEl.appendChild(mark);
      });
    }
    updateDayArrows();
  }
  // 当前日压缩轴进度 0..1 -> 插值后的真实时刻（毫秒）；放大后刻度更平滑且不会重复
  function msAtDayFraction(frac) {
    var g = currentDayGroup();
    if (!g || !g.items.length) return NaN;
    frac = clamp01(frac);
    if (!(dayAxis && dayAxis.length === g.items.length && dayAxisTotal > 0)) {
      var k0 = Math.round(frac * (g.items.length - 1));
      return g.items[k0] ? g.items[k0].ms : NaN;
    }
    var target = frac * dayAxisTotal;
    var lo = 0, hi = dayAxis.length - 1;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (dayAxis[mid] < target) lo = mid + 1; else hi = mid;
    }
    if (lo <= 0) return g.items[0].ms;
    var a = g.items[lo - 1], b = g.items[lo];
    var da = dayAxis[lo] - dayAxis[lo - 1];
    if (!(da > 0)) return b.ms;
    var t = (target - dayAxis[lo - 1]) / da;
    return a.ms + (b.ms - a.ms) * t;
  }
  // 当前日压缩轴进度 0..1 -> 当天组内采样点序号（二分）
  function indexAtDayFraction(frac) {
    var g = currentDayGroup();
    if (!g || !g.items.length) return -1;
    if (!(dayAxis && dayAxis.length === g.items.length && dayAxisTotal > 0)) {
      return Math.round(clamp01(frac) * (g.items.length - 1));
    }
    var target = clamp01(frac) * dayAxisTotal;
    var lo = 0, hi = dayAxis.length - 1;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (dayAxis[mid] < target) lo = mid + 1; else hi = mid;
    }
    if (lo > 0 && Math.abs(dayAxis[lo - 1] - target) <= Math.abs(dayAxis[lo] - target)) lo--;
    return lo;
  }
  function refreshDayHighlight() {
    if (!dayGroups.length || !points.length) return;
    var key = activeDayKeyFor(idx);
    if (key === currentDayKey) return;
    currentDayKey = key;
    resetChartView(); // 切换到另一天时恢复全天视野
    drawCurrentDayChart();
  }
  // 点击/拖动曲线：按当前日压缩轴定位到当天最近的采样点
  function seekByDayFraction(frac) {
    var g = currentDayGroup();
    if (!g || !g.items.length) { seekByTimeFraction(frac); return; }
    var pos = indexAtDayFraction(frac);
    if (pos < 0) return;
    seek(g.items[pos].i);
  }

  // 断开标记容器：模板未更新时动态补建，避免必须重启服务
  function ensureGapsHost() {
    var host = $('tp-chart-gaps');
    if (host) return host;
    var plot = $('tp-chart-plot');
    if (!plot) return null;
    host = document.createElement('div');
    host.className = 'tp-chart-gaps';
    host.id = 'tp-chart-gaps';
    host.setAttribute('aria-hidden', 'true');
    plot.insertBefore(host, plot.querySelector('.tp-chart-unit'));
    return host;
  }

  // 左右日切换箭头：仅当存在上一天 / 下一天时显示
  function updateDayArrows() {
    var pos = -1;
    for (var k = 0; k < dayGroups.length; k++) {
      if (dayGroups[k].key === currentDayKey) { pos = k; break; }
    }
    var prev = $('tp-day-prev'), next = $('tp-day-next');
    if (prev) prev.style.display = pos > 0 ? '' : 'none';
    if (next) next.style.display = pos >= 0 && pos < dayGroups.length - 1 ? '' : 'none';
  }
  // 切换日期：尽量保持当天的时刻，定位到目标日最接近的采样点
  function shiftDay(delta) {
    if (!dayGroups.length) return;
    var pos = -1;
    for (var k = 0; k < dayGroups.length; k++) {
      if (dayGroups[k].key === currentDayKey) { pos = k; break; }
    }
    if (pos < 0) return;
    var target = dayGroups[pos + delta];
    if (!target || !target.items.length) return;
    var ms = timeOfIndex(idx);
    var tod = isNaN(ms) ? 43200000 : (ms - dayStartOf(ms)); // 默认中午 12:00
    var best = 0, bd = Infinity;
    for (var j = 0; j < target.items.length; j++) {
      var d = Math.abs((target.items[j].ms - target.start) - tod);
      if (d < bd) { bd = d; best = j; }
    }
    pause();
    seek(target.items[best].i);
  }
  function bindDayNav() {
    ['tp-day-prev', 'tp-day-next'].forEach(function (id) {
      var el = $(id);
      if (!el) return;
      // 阻止冒泡到曲线绘图区，避免点击箭头触发拖动定位
      el.addEventListener('pointerdown', function (e) { e.stopPropagation(); });
      el.addEventListener('click', function (e) {
        e.stopPropagation();
        shiftDay(id === 'tp-day-prev' ? -1 : 1);
      });
    });
  }

  function setChartPath(id, d) {
    var el = $(id);
    if (el) el.setAttribute('d', d || '');
  }

  function clearSpeedChart() {
    chartTimes = null;
    chartT0 = chartT1 = 0;
    chartAxis = null;
    chartAxisTotal = 0;
    chartGaps = [];
    dayGroups = [];
    currentDayKey = null;
    restStops = [];
    restAreaStops = [];
    dayAxis = null;
    dayAxisTotal = 0;
    dayGaps = [];
    dayPosOfIndex = {};
    resetChartView();
    updateDayArrows();
    ['tp-chart-current-line', 'tp-chart-current-area'].forEach(function (id) {
      var el = $(id);
      if (el) el.setAttribute('d', '');
    });
    var gapsEl = ensureGapsHost();
    if (gapsEl) gapsEl.innerHTML = '';
    chartYMax = 100;
    ['tp-chart-full-area', 'tp-chart-full-line', 'tp-chart-passed-area', 'tp-chart-passed-line'].forEach(function (id) {
      setChartPath(id, '');
    });
    var clip = $('tp-chart-clip');
    if (clip) clip.setAttribute('width', '0');
    var ph = $('tp-chart-playhead');
    if (ph) ph.style.left = '0%';
    var dot = $('tp-chart-dot'), tip = $('tp-chart-tip');
    if (dot) dot.style.top = CHART_Y_BOTTOM + '%';
    if (tip) {
      tip.style.top = CHART_Y_BOTTOM + '%';
      tip.textContent = '0 km/h';
      tip.className = 'tp-chart-tip above';
    }
    var yMax = $('tp-yl-max'), yMid = $('tp-yl-mid');
    if (yMax) yMax.textContent = '100';
    if (yMid) yMid.textContent = '50';
    var xl = $('tp-chart-xlabels');
    if (xl) xl.innerHTML = '<span>—</span><span>—</span><span>—</span><span>—</span><span>—</span>';
    var passed = $('tp-chart-passed');
    if (passed) passed.style.display = '';
  }

  // 时间-速度图：只显示当前日曲线，横轴=当天压缩轴；左右箭头切换日期
  function buildSpeedChart() {
    clearSpeedChart();
    var n = points.length;
    if (!n) return;
    buildRestStops();
    var times = new Array(n), mono = true, prev = -Infinity;
    for (var i = 0; i < n; i++) {
      var ms = parseTimeMs(points[i].t);
      times[i] = ms;
      if (isNaN(ms) || ms < prev) mono = false;
      if (!isNaN(ms)) prev = ms;
    }
    if (mono && n > 1 && !isNaN(times[0]) && times[n - 1] > times[0]) {
      chartTimes = times;
      chartT0 = times[0];
      chartT1 = times[n - 1];
      // 全局压缩轴仍服务于总进度条
      var axisItems = points.map(function (p, k) { return { ms: times[k], speed: Number(p.speed) || 0 }; });
      var ax = buildCompressedAxis(axisItems);
      chartAxis = ax.axis;
      chartAxisTotal = ax.total;
      chartGaps = ax.gaps;
    } else {
      chartTimes = null;
      chartT0 = chartT1 = 0;
      chartAxis = null;
      chartAxisTotal = 0;
      chartGaps = [];
    }

    buildDayGroups();
    resetChartView();
    currentDayKey = activeDayKeyFor(idx);
    drawCurrentDayChart(); // 内含 yMax / x轴标签 / 断开标记 / 箭头 / 昼夜背景 / 超速线
  }

  function updateChartPlayhead(frac) {
    var ph = $('tp-chart-playhead'), clip = $('tp-chart-clip'), dot = $('tp-chart-dot'), tip = $('tp-chart-tip');
    if (!ph) return;
    refreshDayHighlight();
    var dayFrac = dayFracOfIndex(idx);
    // 放大状态下播放越出视口：翻页跟随，让车辆位置始终可见（每页只重绘一次）
    if (playing && chartViewZoomed()) {
      var pv = dayFracToView(dayFrac);
      if (pv < 0 || pv > 1) {
        chartViewStart = dayFrac - chartViewSpan * 0.1;
        clampChartView();
        syncChartZoomUI();
        drawCurrentDayChart();
      }
    }
    var v = dayFracToView(dayFrac);
    var inView = v >= -1e-6 && v <= 1 + 1e-6;
    ph.style.display = inView ? '' : 'none';
    var vis = clamp01(v);
    ph.style.left = (vis * 100).toFixed(2) + '%';
    if (clip) clip.setAttribute('width', (vis * 100).toFixed(2));
    var passed = $('tp-chart-passed');
    if (passed) passed.style.display = vis > 0.0005 ? '' : 'none';
    var yPct = CHART_Y_BOTTOM;
    var p = points[idx];
    if (p) {
      var sp = Math.max(0, Number(p.speed) || 0);
      yPct = CHART_Y_BOTTOM - Math.min(1, sp / chartYMax) * (CHART_Y_BOTTOM - CHART_Y_TOP);
      if (tip) tip.textContent = Math.round(sp) + ' km/h';
    }
    if (dot) dot.style.top = yPct.toFixed(1) + '%';
    if (tip) {
      tip.style.top = yPct.toFixed(1) + '%';
      var cls = 'tp-chart-tip';
      if (vis > 0.84) cls += ' flip';
      // 气泡避开绘图区上下边缘，防止被圆角容器裁切
      if (yPct < 24) cls += ' below';
      else if (yPct > 76) cls += ' above';
      tip.className = cls;
    }
  }

  // 道路吸附开关：可在原始 GPS 连线与纠偏后的道路轨迹之间切换对比
  function bindSnapToggle() {
    var btn = $('tp-snap');
    if (!btn) return;
    syncSnapButton();
    btn.addEventListener('click', function () {
      snapOn = !snapOn;
      try { localStorage.setItem('haul.trackSnap', snapOn ? '1' : '0'); } catch (e) {}
      syncSnapButton();
      refreshDrawing();
      seek(idx);
    });
  }

  function syncSnapButton() {
    var btn = $('tp-snap');
    if (!btn) return;
    btn.classList.toggle('active', snapOn);
    btn.setAttribute('aria-pressed', snapOn ? 'true' : 'false');
  }

  function setSnapStatus(text, state) {
    var el = $('tp-snap-status');
    if (!el) return;
    el.textContent = text;
    el.className = 'tp-snap-status' + (state ? ' ' + state : '');
  }

  function load(id) {
    fileID = Number(id) || 0;
    if (!fileID) return;
    var seq = ++loadSeq;
    pause();
    loadedFileID = 0;
    var restEl = $('ts-rest');
    if (restEl) restEl.textContent = '—';
    setInfo('正在加载轨迹…', '');
    clearSpeedChart();
    snapPath = snapIndex = null;
    snapDiag = null;
    cleanPoints = [];
    cleanMap = null;
    drawPath = [];
    setSnapStatus('');

    // coord=wgs84 用于调试坐标转换
    var params = new URLSearchParams(location.search);
    var coordParam = params.get('coord');
    var url = '/api/track-data?f=' + fileID +
      (coordParam === 'wgs84' ? '&coord=wgs84' : '');
    fetch(url, { cache: 'no-store' })
      .then(function (r) { return r.json(); })
      .then(function (data) {
        // 切换车辆后，旧请求返回的数据一律丢弃，避免污染当前轨迹
        if (seq !== loadSeq) return;
        points = data.points || [];
        trackGpsDistance = Number(data.file && (data.file.gpsDistance || data.file.distance)) || 0;
        if (!points.length) {
          if (map) clearOverlays();
          setInfo('该文件没有有效轨迹点', '');
          clearSpeedChart();
          updateRange();
          return;
        }
        // 接口默认直接返回处理后的轨迹数据
        cleanPoints = points;
        cleanMap = null;
        idx = 0;
        buildSpeedChart();
        loadedFileID = fileID;
        updateTripRest();
        var view = computeView();
        ensureMap(view);
        clearOverlays();
        function show() {
          if (seq !== loadSeq) return;
          applyView(view);
          refreshDrawing();
          seek(0);
          if (coordParam !== 'wgs84') startSnap(seq);
        }
        if (mapReady) show(); else whenMapReady(show);
      })
      .catch(function (e) {
        console.warn('[haul] track-data failed:', e);
        setInfo('轨迹加载失败', '');
      });
  }

  // 当前绘制路径：开启吸附且纠偏成功时使用道路路径，否则用原始 GPS 连线
  function refreshDrawing() {
    // 重绘前先移除上一次的完整轨迹与起终点，否则纠偏回调/切换车辆会
    // 把旧折线变成"孤儿"覆盖物留在地图上，表现为多辆车轨迹叠加。
    clearPathOverlays();
    if (snapOn && snapPath && snapPath.length) {
      drawPath = snapPath.map(function (p) { return [p.x, p.y]; });
    } else {
      drawPath = cleanPoints.map(function (p) { return [p.lng, p.lat]; });
    }
    drawFull();
    drawEndpoints();
    drawRestMarkers();
    drawRestAreaMarkers();
    // 状态栏只反馈道路吸附状态，不展示任何数据清洗信息
    setSnapStatus(snapOn && snapPath ? '已吸附至道路' : '', snapOn && snapPath ? 'ok' : '');
  }

  // 纠偏完成后重绘：保留当前回放进度
  function redrawAfterSnap() {
    refreshDrawing();
    seek(idx);
  }

  // 在 path[a..b] 折线段上找 (px,py) 的最近点：返回分数索引（段 k→k+1 内为 k+t）
  // 与真实垂距（米）。纠偏路径在长直高速上相邻顶点可相隔数公里，只取最近顶点
  // 会让车辆图标在几公里间跳动、已驶过轨迹截断点也偏；投影到线段可精确贴合。
  function nearestOnPath(path, px, py, a, b) {
    var m = path.length;
    if (a > b) { var sw = a; a = b; b = sw; }
    if (a < 0) a = 0;
    if (b >= m) b = m - 1;
    if (a > b) a = b;
    var cosLat = Math.cos(py * Math.PI / 180);
    var ux = px * cosLat, uy = py;
    if (a === b) {
      var q = path[a];
      var dx0 = (q.x - px) * cosLat, dy0 = q.y - py;
      return { f: a, d: Math.sqrt(dx0 * dx0 + dy0 * dy0) * 111320 };
    }
    var bestF = a, bestD = Infinity;
    for (var k = a; k < b; k++) {
      var A = path[k], B = path[k + 1];
      var ax = A.x * cosLat, ay = A.y, bx = B.x * cosLat, by = B.y;
      var vx = bx - ax, vy = by - ay;
      var L = vx * vx + vy * vy;
      var t = 0;
      if (L > 0) {
        t = ((ux - ax) * vx + (uy - ay) * vy) / L;
        if (t < 0) t = 0; else if (t > 1) t = 1;
      }
      var qx = ax + t * vx, qy = ay + t * vy;
      var ddx = ux - qx, ddy = uy - qy;
      var d2 = ddx * ddx + ddy * ddy;
      if (d2 < bestD) { bestD = d2; bestF = k + t; }
    }
    return { f: bestF, d: Math.sqrt(bestD) * 111320 };
  }

  // 把回放采样点映射到吸附路径索引：
  // 先按时间在密集吸附采样点中定位相邻点，再在这几个点对应的吸附路径区间内
  // 投影到折线段找最近点（分数索引）。不能直接取“时间最近的采样点索引”——
  // 车辆行驶段在均匀点数采样下时间间隔可达数分钟，按时间取会偏差数公里。
  function snapIndexForPlayback(playback, dense, denseIndex, snapPath) {
    var out = new Array(playback.length);
    var n = dense.length, m = snapPath.length;
    if (!n || !m) { for (var z = 0; z < out.length; z++) out[z] = 0; return out; }
    var dTimes = dense.map(function (p) { return Date.parse(String(p.t).replace(/-/g, '/')); });
    var prev = 0;
    for (var j = 0; j < playback.length; j++) {
      var t = Date.parse(String(playback[j].t).replace(/-/g, '/'));
      // 二分查找时间上最接近的密集采样点
      var lo = 0, hi = n - 1;
      while (lo < hi) {
        var mid = (lo + hi) >> 1;
        if (dTimes[mid] < t) lo = mid + 1; else hi = mid;
      }
      var di = lo;
      if (lo > 0 && Math.abs(dTimes[lo - 1] - t) <= Math.abs(dTimes[lo] - t)) di = lo - 1;
      var a = denseIndex[Math.max(0, di - 1)];
      var b = denseIndex[Math.min(n - 1, di + 1)];
      if (a == null) a = 0;
      if (b == null) b = a;
      if (a > b) { var tmp = a; a = b; b = tmp; }
      if (a < 0) a = 0;
      if (b >= m) b = m - 1;
      if (a > b) a = b;
      // 在局部路径区间内投影找最近点，保证回放进度单调不回退
      var r = nearestOnPath(snapPath, playback[j].lng, playback[j].lat, a, b);
      var f = r.f;
      if (f < prev) f = prev;
      out[j] = f;
      prev = f;
    }
    return out;
  }

  // 回放点到吸附路径的贴合度统计（调试用）：最大/平均偏差、>500m/>1000m 点数、回退次数
  function snapMappingDiag(playback, path, map) {
    var n = playback.length, m = path.length;
    var maxM = 0, sumM = 0, far500 = 0, far1000 = 0, backSteps = 0, prev = -1, worst = -1;
    for (var j = 0; j < n; j++) {
      var f = map[j];
      if (f < prev) backSteps++;
      prev = f;
      var k = Math.floor(f);
      if (k < 0) k = 0;
      if (k >= m) k = m - 1;
      var p = playback[j];
      var r = nearestOnPath(path, p.lng, p.lat, Math.max(0, k - 1), Math.min(m - 1, k + 2));
      var d = r.d;
      sumM += d;
      if (d > maxM) { maxM = d; worst = j; }
      if (d > 500) far500++;
      if (d > 1000) far1000++;
    }
    return {
      maxM: Math.round(maxM), avgM: n ? Math.round(sumM / n) : 0,
      far500: far500, far1000: far1000, backSteps: backSteps,
      worstIdx: worst,
      firstCut: n ? Math.round(map[0] * 10) / 10 : 0,
      lastCut: n ? Math.round(map[n - 1] * 10) / 10 : 0,
      pathLen: m
    };
  }

  var SNAP_SAMPLE_MAX = 8000;

  // 启动道路吸附（异步分块调用高德轨迹纠偏）
  function startSnap(seq) {
    if (!cleanPoints.length) return;
    // 同一文件的纠偏结果可复用
    var cacheKey = String(fileID);
    if (snapCache[cacheKey]) {
      snapPath = snapCache[cacheKey].path;
      snapIndex = snapCache[cacheKey].index;
      snapDiag = snapCache[cacheKey].diag;
      redrawAfterSnap();
      return;
    }
    if (!window.haulTrackSnap || typeof window.haulTrackSnap.snap !== 'function') {
      setSnapStatus('吸附组件未加载', 'warn');
      return;
    }
    setSnapStatus('道路吸附中… 0/1', 'loading');
    var coordParam = new URLSearchParams(location.search).get('coord');
    var snapUrl = '/api/track-data?f=' + fileID + '&max=' + SNAP_SAMPLE_MAX +
      (coordParam === 'wgs84' ? '&coord=wgs84' : '');
    // 吸附单独取更密集的采样点：长轨迹按 4000 点采样时间距过大，纠偏会中途截断
    fetch(snapUrl, { cache: 'no-store' })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; })
      .then(function (snapData) {
        if (seq !== loadSeq) return;
        var snapPoints = (snapData && snapData.points && snapData.points.length > cleanPoints.length)
          ? snapData.points : cleanPoints;
        window.haulTrackSnap.snap(snapPoints, function (done, total) {
          if (seq === loadSeq) setSnapStatus('道路吸附中… ' + done + '/' + total, 'loading');
        }, function (err, result) {
          if (seq !== loadSeq) return;
          if (err || !result) {
            setSnapStatus('吸附不可用 · 显示直线连线', 'warn');
            return;
          }
          snapPath = result.path;
          snapIndex = snapIndexForPlayback(cleanPoints, snapPoints, result.index, snapPath);
          snapDiag = snapMappingDiag(cleanPoints, snapPath, snapIndex);
          snapCache[cacheKey] = { path: snapPath, index: snapIndex, diag: snapDiag };
          redrawAfterSnap();
          if (result.failed) setSnapStatus('已吸附 · 部分区段降级', 'warn');
        });
      });
  }

  // 等地图底图首帧就绪后再执行；已就绪则立即执行
  function whenMapReady(fn) {
    if (mapReady) { fn(); return; }
    pendingCallbacks.push(fn);
  }

  // 仅清理底图轨迹与起终点；回放折线和车辆标记由 seek 流程管理
  function clearPathOverlays() {
    if (map) {
      restMarkers.forEach(function (o) { if (o) map.remove(o); });
      restAreaMarkers.forEach(function (o) { if (o) map.remove(o); });
    }
    restMarkers = [];
    restAreaMarkers = [];
    if (!map) return;
    [fullLine, prevDayLine.line, todayLine.line, startMarker, endMarker].forEach(function (o) {
      if (o) map.remove(o);
    });
    fullLine = startMarker = endMarker = null;
    prevDayLine.line = todayLine.line = null;
    coloredRange = null;
  }

  function clearOverlays() {
    if (map) {
      restMarkers.forEach(function (o) { if (o) map.remove(o); });
      restAreaMarkers.forEach(function (o) { if (o) map.remove(o); });
    }
    restMarkers = [];
    restAreaMarkers = [];
    if (!map) {
      fullLine = passedLine = carMarker = startMarker = endMarker = null;
      prevDayLine.line = todayLine.line = null;
      coloredRange = null;
      return;
    }
    var list = [fullLine, passedLine, carMarker, startMarker, endMarker, prevDayLine.line, todayLine.line];
    list.forEach(function (o) { if (o) map.remove(o); });
    fullLine = passedLine = carMarker = startMarker = endMarker = null;
    prevDayLine.line = todayLine.line = null;
    coloredRange = null;
    carLabelKey = '';
  }

  function path() {
    return drawPath;
  }

  function drawFull() {
    // 整条轨迹默认浅灰（未到日期），在此底图上叠加浅红/深灰/红色分段
    fullLine = new AMap.Polyline({
      path: path(),
      strokeColor: '#B9BCC3',
      strokeWeight: 5,
      strokeOpacity: 1,
      lineJoin: 'round',
      lineCap: 'round',
      borderWeight: 2,
      borderColor: '#FFFFFF',
      zIndex: 20
    });
    map.add(fullLine);
  }

  // 回放点 j 在 drawPath（可能为吸附路径）上的整数截断点
  function cutForPlaybackIndex(j) {
    var cut = j;
    if (snapOn && snapIndex && snapIndex[j] != null) {
      var last = drawPath.length - 1;
      if (last < 0) last = 0;
      var f = snapIndex[j];
      if (f >= last) cut = last;
      else if (f > 0) cut = Math.floor(f);
      else cut = 0;
    }
    if (cut >= drawPath.length) cut = drawPath.length - 1;
    if (cut < 0) cut = 0;
    return cut;
  }

  // 创建或更新一条分色折线（当前日之前浅红 / 当天未走深灰）
  function setDayLine(ref, pts, color, zIndex) {
    var line = ref.line;
    if (pts.length < 2) {
      if (line) { map.remove(line); ref.line = null; }
      return;
    }
    if (line) {
      line.setPath(pts);
    } else {
      ref.line = new AMap.Polyline({
        path: pts,
        strokeColor: color,
        strokeWeight: 5,
        strokeOpacity: 1,
        lineJoin: 'round',
        lineCap: 'round',
        borderWeight: 2,
        borderColor: '#FFFFFF',
        zIndex: zIndex
      });
      map.add(ref.line);
    }
  }

  // 地图分色：整条默认浅灰(drawFull) / 当前日之前浅红 / 当天未走深灰 / 当天已走红色(passedLine)
  function updateDayColoredLines(cut) {
    if (!map || !drawPath.length) return;
    var g = currentDayGroup();
    if (!g || !g.items.length) {
      setDayLine(prevDayLine, [], '', 21);
      setDayLine(todayLine, [], '', 22);
      coloredRange = null;
      return;
    }
    var startCut = cutForPlaybackIndex(g.items[0].i);
    var endCut = cutForPlaybackIndex(g.items[g.items.length - 1].i);
    var sig = currentDayKey + '|' + startCut + '|' + endCut + '|' + drawPath.length + '|' + snapOn;
    if (coloredRange === sig) return; // 当天分段未变，避免每帧 setPath
    coloredRange = sig;
    setDayLine(prevDayLine, drawPath.slice(0, startCut + 1), '#E8A0A5', 21);
    setDayLine(todayLine, drawPath.slice(startCut, endCut + 1), '#4A4E57', 22);
  }

  function drawEndpoints() {
    if (!points.length || !drawPath.length) return;
    var s = points[0], e = points[points.length - 1];
    var sp = drawPath[0], ep = drawPath[drawPath.length - 1];
    startMarker = new AMap.Marker({
      position: sp,
      offset: new AMap.Pixel(-11, -11),
      content: '<div class="amap-track-end start"><span>起</span></div>',
      title: '起点 · ' + (s.addr || ''),
      zIndex: 30
    });
    endMarker = new AMap.Marker({
      position: ep,
      offset: new AMap.Pixel(-11, -11),
      content: '<div class="amap-track-end end"><span>终</span></div>',
      title: '终点 · ' + (e.addr || ''),
      zIndex: 30
    });
    map.add([startMarker, endMarker]);
  }

  function restDurationText(ms) {
    var h = ms / 3600000;
    if (h >= 1) return (Math.round(h * 10) / 10) + ' 小时';
    return Math.max(1, Math.round(ms / 60000)) + ' 分钟';
  }

  function restDateTime(ms) {
    var d = new Date(ms);
    function p(v) { return (v < 10 ? '0' : '') + v; }
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  // 累计里程：优先里程表首末读数差（与顶栏行程摘要一致）；无里程表数据时按进度折算 GPS 累计里程
  function travelKmAtPoint(p, pointIdx) {
    var odoStart = points.length ? (Number(points[0].odo) || 0) : 0;
    var odoKm = Math.max(0, (Number(p.odo) || 0) - odoStart);
    if (odoKm > 0) return odoKm;
    var odoLast = points.length ? (Number(points[points.length - 1].odo) || 0) : 0;
    if (odoLast > odoStart) return 0; // 有里程表但当前尚未起步
    if (points.length <= 1 || trackGpsDistance <= 0) return 0;
    var i = typeof pointIdx === 'number' ? pointIdx : idx;
    return trackGpsDistance * i / (points.length - 1);
  }

  // 休息点对应的累计路程（公里）
  function restTravelKm(c) {
    if (!points.length || !c.periods || !c.periods.length) return 0;
    var idx = c.periods[0].index;
    var pt = points[idx] || points[0];
    return travelKmAtPoint(pt, idx);
  }

  function restStopTitle(c, no) {
    var travel = restTravelKm(c).toFixed(1) + ' 公里';
    var head = no ? '休息点 #' + no + ' · ' : '休息点 · ';
    if (c.count === 1) {
      var s = c.periods[0];
      return head + '休息 ' + restDurationText(s.durationMs) + ' · ' + restDateTime(s.startMs) + ' ~ ' + restDateTime(s.endMs) + ' · 已行驶 ' + travel;
    }
    return head + '累计 ' + restDurationText(c.totalMs) + '（最长 ' + restDurationText(c.maxMs) + '）· 已行驶 ' + travel;
  }

  function restDistM(a, b) {
    var dy = (a.lat - b.lat) * 111320;
    var dx = (a.lng - b.lng) * 111320 * Math.cos(b.lat * Math.PI / 180);
    return Math.sqrt(dx * dx + dy * dy);
  }

  // 休息点序号显示为带圈数字：1-20 用 ①-⑳，21-35 用 ㉑-㉟，36-50 用 ㊱-㊿，超出则回退为 (N)
  function restNoText(no) {
    var c1 = '①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳';
    if (no >= 1 && no <= 20) return c1.charAt(no - 1);
    if (no >= 21 && no <= 35) return String.fromCharCode(0x3251 + (no - 21));
    if (no >= 36 && no <= 50) return String.fromCharCode(0x32B1 + (no - 36));
    return '(' + no + ')';
  }

  // 在休息点轨迹位置上添加气泡标志，气泡内显示「① 累计路程公里」；
  // 吸附路径可用时贴合到绘制路径
  function drawRestMarkers() {
    if (!map || !drawPath.length || !restStops.length) return;
    var startPt = points[0], endPt = points[points.length - 1];
    var no = 0;
    restStops.forEach(function (c) {
      // 起点/终点附近的休息不显示（多为出发前、到达后的停放）
      if (startPt && endPt && (restDistM(c, startPt) <= REST_ENDPOINT_M || restDistM(c, endPt) <= REST_ENDPOINT_M)) return;
      no++;
      var pos = [c.lng, c.lat];
      var i = c.periods[0].index;
      if (snapOn && snapIndex && snapIndex[i] != null) {
        var cut = cutForPlaybackIndex(i);
        if (drawPath[cut]) pos = drawPath[cut];
      } else if (drawPath.length === points.length && drawPath[i]) {
        pos = drawPath[i];
      }
      var distText = restNoText(no) + ' ' + restTravelKm(c).toFixed(1) + '公里';
      var marker = new AMap.Marker({
        position: pos,
        content: '<div class="amap-rest-wrap"><div class="amap-track-rest"><span>' + distText + '</span></div></div>',
        title: restStopTitle(c, no),
        zIndex: 28
      });
      restMarkers.push(marker);
    });
    if (restMarkers.length) map.add(restMarkers);
  }

  function areaRestTitle(c) {
    var travel = restTravelKm(c).toFixed(1) + ' 公里';
    var s = c.periods[0];
    var head;
    if (c.count === 1) {
      head = '休息区停车 ' + restDurationText(s.durationMs);
    } else {
      head = '休息区停车 · 累计 ' + restDurationText(c.totalMs) + '（最长 ' + restDurationText(c.maxMs) + '）';
    }
    var t = head + ' · ' + restDateTime(s.startMs) + ' ~ ' + restDateTime(s.endMs) + ' · 已行驶 ' + travel;
    if (s.address) t += ' · ' + s.address;
    return t;
  }

  // 休息区内连续零速超过 10 分钟的停车点：在轨迹位置标注小圆圈「休」
  function drawRestAreaMarkers() {
    if (!map || !drawPath.length || !restAreaStops.length) return;
    var startPt = points[0], endPt = points[points.length - 1];
    restAreaStops.forEach(function (c) {
      // 起点/终点附近不显示
      if (startPt && endPt && (restDistM(c, startPt) <= REST_ENDPOINT_M || restDistM(c, endPt) <= REST_ENDPOINT_M)) return;
      // 已被长时休息气泡标注的位置不重复显示
      for (var k = 0; k < restStops.length; k++) {
        if (restDistM(c, restStops[k]) <= REST_CLUSTER_M) return;
      }
      var pos = [c.lng, c.lat];
      var i = c.periods[0].index;
      if (snapOn && snapIndex && snapIndex[i] != null) {
        var cut = cutForPlaybackIndex(i);
        if (drawPath[cut]) pos = drawPath[cut];
      } else if (drawPath.length === points.length && drawPath[i]) {
        pos = drawPath[i];
      }
      var marker = new AMap.Marker({
        position: pos,
        content: '<div class="amap-rest-mini-wrap"><div class="amap-rest-mini">休</div></div>',
        title: areaRestTitle(c),
        zIndex: 27
      });
      restAreaMarkers.push(marker);
    });
    if (restAreaMarkers.length) map.add(restAreaMarkers);
  }

  // 计算轨迹的包围盒与合适缩放级别
  // 面板悬浮在地图上，视野需按"未被遮挡的可用区域"计算，并把中心偏移到可用区域中央
  function computeView() {
    var minLng = Infinity, maxLng = -Infinity, minLat = Infinity, maxLat = -Infinity;
    // 用清洗后的点算视野，避免漂移尖刺把地图缩得过小
    var boxPts = cleanPoints.length ? cleanPoints : points;
    for (var i = 0; i < boxPts.length; i++) {
      var p = boxPts[i];
      if (p.lng < minLng) minLng = p.lng;
      if (p.lng > maxLng) maxLng = p.lng;
      if (p.lat < minLat) minLat = p.lat;
      if (p.lat > maxLat) maxLat = p.lat;
    }
    var view = {
      centerLng: (minLng + maxLng) / 2,
      centerLat: (minLat + maxLat) / 2,
      zoom: 14
    };
    var spanLng = maxLng - minLng;
    var spanLat = maxLat - minLat;
    // 车辆基本静止时给默认缩放
    if (spanLng < 1e-5 && spanLat < 1e-5) {
      return view;
    }

    // 悬浮面板占用的边距（像素）
    var el = $('track-amap');
    var W = (el && el.clientWidth) || 1200;
    var H = (el && el.clientHeight) || 700;
    var body = $('track-body');
    var hidden = !!(body && body.classList.contains('panel-hidden'));
    var inset = { left: hidden ? 24 : 336, right: 24, top: 24, bottom: 140 };
    var availW = Math.max(240, W - inset.left - inset.right);
    var availH = Math.max(200, H - inset.top - inset.bottom);

    // 高德按 256px 瓦片渲染：zoom z 时世界宽 = 256 * 2^z 像素，
    // 故每像素对应的经/纬度 = 360 / (256 * 2^z)。
    // 要求可视范围 ≈ 轨迹跨度的 1.25 倍（四周留白），横竖两个方向都要满足。
    var pad = 1.25;
    var zLng = Math.log2(360 * availW / (256 * spanLng * pad));
    var zLat = Math.log2(360 * availH / (256 * spanLat * pad));
    view.zoom = Math.round(Math.min(zLng, zLat));
    // 调试参数 ?zoom=N 可强制缩放级别，便于放大核对轨迹与道路的贴合度
    var zoomOverride = Number(new URLSearchParams(location.search).get('zoom'));
    if (zoomOverride >= 4 && zoomOverride <= 19) view.zoom = zoomOverride;
    view.zoom = Math.max(4, Math.min(19, view.zoom));

    // 把轨迹中心移到可用区域中央：换算成经纬度偏移
    var degPerPx = 360 / (256 * Math.pow(2, view.zoom));
    var shiftX = (inset.left - inset.right) / 2;   // 内容需右移的像素
    var shiftY = (inset.top - inset.bottom) / 2;   // 内容需下移的像素
    view.centerLng -= shiftX * degPerPx;
    view.centerLat += shiftY * degPerPx;
    return view;
  }

  function applyView(view) {
    if (!map) return;
    // 地图创建时已使用该视野，跳过重复定位
    if (createdView && createdView.zoom === view.zoom &&
        createdView.centerLng === view.centerLng &&
        createdView.centerLat === view.centerLat) {
      createdView = null;
      return;
    }
    map.setZoomAndCenter(view.zoom, [view.centerLng, view.centerLat]);
  }

  // 手动计算视野：不使用 setFitView —— 数千点折线会让高德算出异常缩放级别，
  // 导致底图瓦片请求失败（只剩白底）。
  function fitBounds() {
    if (!map || !points.length) return;
    applyView(computeView());
  }

  // 侧边栏显隐：只让地图感知容器尺寸变化，保持当前中心与缩放不变，
  // 背景地图不平移、不缩放。
  function resizeOnly() {
    if (!map) return;
    if (map.resize) { try { map.resize(); } catch (e) {} }
  }

  // 显式重新适配视野（供外部按需调用，例如窗口尺寸变化）
  function refit() {
    if (!map || !points.length) return;
    if (map.resize) { try { map.resize(); } catch (e) {} }
    applyView(computeView());
  }

  // 回放跟随：仅当车辆「移出地图画布」或「被左侧面板/底部播放器/顶部图例遮挡」时，
  // 才把车辆坐标设为地图中心（不改变缩放）。用户手动拖动地图后，只要车辆仍在可见区域
  // 且未被遮挡，绝不重新居中，保留用户当前的浏览位置。
  // 车辆在安全区/接近边缘时不做任何移动，也无需限频，避免拖垮瓦片加载。
  function pointInRect(rc, cx, cy, pad) {
    return rc.width > 0 && rc.height > 0 &&
      cx >= rc.left - pad && cx <= rc.right + pad &&
      cy >= rc.top - pad && cy <= rc.bottom + pad;
  }

  function carOccluded(px, rect) {
    var cx = rect.left + px.x, cy = rect.top + px.y;
    var body = $('track-body');
    // 左侧车辆列表面板（展开时遮挡地图左侧）
    if (body && !body.classList.contains('panel-hidden')) {
      var panel = document.querySelector('.track-panel');
      if (panel && pointInRect(panel.getBoundingClientRect(), cx, cy, FOLLOW_OCC_PAD)) return true;
    }
    // 底部回放控制条
    var player = document.querySelector('.track-player');
    if (player && pointInRect(player.getBoundingClientRect(), cx, cy, FOLLOW_OCC_PAD)) return true;
    // 右上角道路吸附信息条
    var snapbar = document.querySelector('.track-body .snap-bar');
    if (snapbar && pointInRect(snapbar.getBoundingClientRect(), cx, cy, FOLLOW_OCC_PAD)) return true;
    return false;
  }

  function keepCarVisible(carPos) {
    if (!map || !carPos || !mapReady) return;
    var el = $('track-amap');
    if (!el) return;
    var rect = el.getBoundingClientRect();
    if (!(rect.width > 0 && rect.height > 0)) return;
    var px;
    try { px = map.lngLatToContainer(carPos); } catch (e) { return; }
    if (!px || !isFinite(px.x) || !isFinite(px.y)) return;

    // 车辆已移出地图画布（容器范围）→ 必须跟随
    var offCanvas = px.x < 0 || px.x > rect.width || px.y < 0 || px.y > rect.height;
    if (!offCanvas && !carOccluded(px, rect)) return;

    // 将车辆坐标设为地图中心；immediately=true 跳过平滑动画，回放时一步到位
    try {
      map.setCenter(carPos, true);
      followPans++;
    } catch (e) {}
  }

  function seek(i) {
    if (!points.length) return;
    idx = Math.max(0, Math.min(i, points.length - 1));
    idx = nextActiveIndex(idx); // 全天静止日不显示：跳到下一个有速度日期的首点
    refreshDayHighlight(); // 跨天时自动切换图表曲线与地图分色
    var p = points[idx];
    // 原始点 -> 清洗后点 -> 绘制路径点，两级映射；被剔除点落在前一个保留点上
    // 注意：信息面板仍显示原始点的时间/速度/地址，仅地图位置落在保留点
    var j = cleanMap ? cleanMap[idx] : idx;
    var cut = j, snapPos = null;
    if (snapOn && snapIndex && snapIndex[j] != null) {
      var last = drawPath.length - 1;
      if (last < 0) last = 0;
      var f = snapIndex[j];
      if (f >= last) {
        cut = last;
      } else if (f > 0) {
        var k0 = Math.floor(f), ft = f - k0;
        var A = drawPath[k0], B = drawPath[k0 + 1];
        cut = k0;
        // 投影在线段内部时用精确投影点，回放车辆沿吸附路径连续移动，
        // 不会在稀疏的纠偏顶点之间跳动
        if (ft > 1e-9) snapPos = [A[0] + (B[0] - A[0]) * ft, A[1] + (B[1] - A[1]) * ft];
      } else {
        cut = 0;
      }
    }
    if (cut >= drawPath.length) cut = drawPath.length - 1;
    if (cut < 0) cut = 0;
    var carPos = snapPos || drawPath[cut] || [p.lng, p.lat];

    // 地图分色：当前日之前浅红、当天未走深灰
    updateDayColoredLines(cut);
    // 当天已驶过轨迹：红色，从当天起点到当前位置（前几天由浅红段表示）
    var gNow = currentDayGroup();
    var startCut = gNow && gNow.items.length ? cutForPlaybackIndex(gNow.items[0].i) : 0;
    if (startCut > cut) startCut = cut;
    // 复用折线对象逐帧 setPath，避免每帧新建覆盖物
    var passedPath = drawPath.slice(startCut, cut + 1);
    if (snapPos) passedPath.push(snapPos);
    var hasPassed = passedPath.length > 1;
    if (hasPassed) {
      if (passedLine) {
        passedLine.setPath(passedPath);
      } else {
        passedLine = new AMap.Polyline({
          path: passedPath,
          strokeColor: '#D71019',
          strokeWeight: 6,
          strokeOpacity: 1,
          lineJoin: 'round',
          lineCap: 'round',
          borderWeight: 2,
          borderColor: '#FFFFFF',
          zIndex: 23
        });
        map.add(passedLine);
      }
    } else if (passedLine) {
      map.remove(passedLine);
      passedLine = null;
    }

    // 车辆标记：配套文字显示从起点到当前的累计里程（里程表读数差），不再显示速度
    var odoKm = travelKmAtPoint(p, idx).toFixed(1);
    var content =
      '<div class="amap-car selected moving">' +
        '<span class="amap-pulse"></span><i></i>' +
        '<span class="amap-car-label">已行驶 <b>' + odoKm + '</b> 公里</span>' +
      '</div>';
    if (carMarker) {
      carMarker.setPosition(carPos);
      // 里程文字按 0.1km 取整，变化不频繁；未变化时不重建 HTML，降低回放时的 DOM/渲染开销
      if (carLabelKey !== odoKm) {
        carMarker.setContent(content);
        carLabelKey = odoKm;
      }
    } else {
      carMarker = new AMap.Marker({
        position: carPos,
        offset: new AMap.Pixel(-15, -15),
        content: content,
        zIndex: 60
      });
      carLabelKey = odoKm;
      map.add(carMarker);
    }

    // 回放中：不论当前缩放级别，都保证车辆留在可视安全区内
    if (playing) keepCarVisible(carPos);

    updateRange();
    updateInfo(p);
  }

  function updateRange() {
    var range = $('tp-range');
    var frac = points.length > 1 ? timeFracOfIndex(idx) : 0;
    if (range) {
      range.max = '1000';
      range.value = String(Math.round(frac * 1000));
    }
    updateChartPlayhead(frac);
  }

  function updateInfo(p) {
    var timeText = p.t || '—';
    var ms = parseTimeMs(p.t);
    if (!isNaN(ms) && trackDayTotal > 0) {
      var dayNo = Math.round((dayStartOf(ms) - trackDayStartMs) / 86400000) + 1;
      if (dayNo < 1) dayNo = 1;
      if (dayNo > trackDayTotal) dayNo = trackDayTotal;
      timeText = dayNo + ' / ' + trackDayTotal + '  ' + timeText;
    }
    setInfo(timeText, p.addr || '');
    var sp = $('tp-speed'); if (sp) sp.textContent = p.speed || 0;
    var dr = $('tp-dir'); if (dr) dr.textContent = p.dir || '—';
    // 里程显示本次轨迹从起点到当前的累计路程（里程表差值），不显示车辆总里程
    var od = $('tp-odo');
    if (od) {
      od.textContent = travelKmAtPoint(p, idx).toFixed(1);
    }
  }

  function setInfo(time, addr) {
    var t = $('tp-time'); if (t) t.textContent = time;
    var a = $('tp-addr'); if (a) a.textContent = addr || '—';
  }

  function play() {
    if (!points.length || playing) return;
    if (atPlaybackEnd()) seek(0);
    playing = true;
    toggleIcons();
    // 基础间隔 120ms，倍速越大间隔越短
    var interval = Math.max(16, Math.round(120 / rate));
    timer = setInterval(function () {
      if (atPlaybackEnd()) { pause(); return; }
      seek(idx + 1);
    }, interval);
  }

  function pause() {
    playing = false;
    if (timer) { clearInterval(timer); timer = null; }
    toggleIcons();
  }

  // 单个图标按播放状态切换 path：暂停态显示三角，播放态显示双竖线
  var ICON_PAUSE = 'M8 5v14M16 5v14';
  var ICON_PLAY = 'M7 5l12 7-12 7z';

  function toggleIcons() {
    var path = $('tp-icon-path');
    if (path) {
      path.setAttribute('d', playing ? ICON_PAUSE : ICON_PLAY);
      if (playing) {
        path.setAttribute('fill', 'none');
        path.setAttribute('stroke', 'currentColor');
        path.setAttribute('stroke-width', '2.4');
      } else {
        path.setAttribute('fill', 'currentColor');
        path.setAttribute('stroke', 'none');
        path.removeAttribute('stroke-width');
      }
    }
    var btn = $('tp-toggle');
    if (btn) {
      var label = playing ? '暂停' : '播放';
      btn.title = label;
      btn.setAttribute('aria-label', label);
    }
  }

  window.haulTrack = {
    load: load,
    play: play,
    pause: pause,
    seek: seek,
    resize: resizeOnly,
    refit: refit,
    debug: function (full) {
      var d = {
        points: points.length,
        drawn: drawPath.length,
        snapped: !!(snapPath && snapPath.length),
        mapped: snapIndex ? snapIndex.length : 0,
        mapping: snapDiag,
        chart: {
          dayMode: true,
          days: dayGroups.length,
          currentDay: currentDayKey,
          dayAxisTotal: Math.round(dayAxisTotal),
          dayGaps: dayGaps.length,
          timed: !!(chartTimes && chartTimes.length),
          yMax: chartYMax,
          zoom: Number((1 / chartViewSpan).toFixed(3)),
          viewStart: Number(chartViewStart.toFixed(5)),
          viewSpan: Number(chartViewSpan.toFixed(5)),
          path: (function () { var el = $('tp-chart-current-line'); return el ? el.getAttribute('d').length : 0; })()
        },
        restStops: restStops.length,
        restAreaStops: restAreaStops.length,
        overlays: map && map.getAllOverlays ? {
          polylines: map.getAllOverlays('polyline').length,
          markers: map.getAllOverlays('marker').length
        } : null,
        view: (function () {
          if (!map || !mapReady) return null;
          try {
            var c = map.getCenter();
            var carPx = null;
            if (carMarker) {
              var pos = carMarker.getPosition();
              var px = map.lngLatToContainer(pos);
              if (px) carPx = [Math.round(px.getX ? px.getX() : px.x), Math.round(px.getY ? px.getY() : px.y)];
            }
            return { zoom: map.getZoom(), center: [c.lng, c.lat], carPx: carPx, pans: followPans };
          } catch (e) { return null; }
        })(),
        head: drawPath.slice(0, 3)
      };
      if (full) { d.path = snapPath; d.index = snapIndex; }
      return d;
    }
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();

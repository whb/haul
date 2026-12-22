/**
 * Haul 轨迹清洗 · 清洗前后对比地图（高德 JS API v2）
 *
 * 视觉约定：
 *  - 清洗前（原始）轨迹：橙色 #F59E0B（细线，处于底层）
 *  - 清洗后轨迹：翠绿 #0E9F6E（细线，置于上层）
 *  - 未清洗的保留点：蓝色 #2563EB 小圆点（按视野抽稀，置于轨迹线上层）
 *  - 异常点：正红 #D71019 圆点；异常偏离段：正红虚线（锚点 → 被剔除点 → 回归点）
 * 点击右侧异常段或地图上的异常点可定位并查看详情。
 */
(function () {
  'use strict';

  var map = null;
  var mapReady = false;
  var createdView = null;
  var pendingCallbacks = [];

  var fileID = 0;
  var loadSeq = 0;

  var rawPath = [];
  var cleanPath = [];
  var removedTotal = 0;
  var segments = [];

  var rawLine = null;
  var cleanLine = null;
  var segLines = [];
  var anomMarkers = [];
  var cleanDots = [];        // 未清洗（保留）点：蓝色小圆点
  var dotTimer = null;
  var selectedHalo = null;
  var haloOnMap = false;
  var infoWindow = null;

  var selectedSeg = -1;
  var pointFocus = { seg: -1, pt: -1 }; // 当前联动的异常点（右侧点明细 ↔ 地图）
  var pointOverlays = [];               // 联动覆盖物：异常点/可信点标记、连线、距离标签
  var layerOn = { raw: true, clean: true, dots: true, anom: true };
  var DOT_COLOR = '#2563EB';
  var DOT_TARGET = 420;      // 单屏最多渲染蓝点数，超出则按视野抽稀

  var REASON_LABEL = { drift: '往返漂移', jump: '位移跳变', 'odo-back': '里程表倒流', 'time-empty': '时间为空' };

  function $(id) { return document.getElementById(id); }

  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  function init() {
    fileID = Number(window.haulCleanFileID) || 0;
    if (typeof AMap === 'undefined') {
      var fb = $('clean-map-fallback');
      if (fb) fb.hidden = false;
      return;
    }
    bindControls();
    bindLayerToggles();
    if (fileID > 0) load(fileID);
  }

  function bindControls() {
    var zi = $('clean-zoom-in'), zo = $('clean-zoom-out'), fit = $('clean-fit');
    if (zi) zi.addEventListener('click', function () { if (map) map.zoomIn(); });
    if (zo) zo.addEventListener('click', function () { if (map) map.zoomOut(); });
    if (fit) fit.addEventListener('click', function () { refit(); });
  }

  function bindLayerToggles() {
    document.querySelectorAll('.clean-layer-toggle').forEach(function (btn) {
      btn.addEventListener('click', function () {
        var key = btn.dataset.layer;
        if (!(key in layerOn)) return;
        layerOn[key] = !layerOn[key];
        btn.classList.toggle('active', layerOn[key]);
        applyLayers();
      });
    });
  }

  function toggleOverlay(o, on) {
    if (!o) return;
    try { if (on) o.show(); else o.hide(); } catch (e) {}
  }

  function applyLayers() {
    toggleOverlay(rawLine, layerOn.raw);
    toggleOverlay(cleanLine, layerOn.clean);
    drawCleanDots();
    segLines.forEach(function (o) { toggleOverlay(o, layerOn.anom); });
    syncAnomMarkers();
    if (selectedHalo && haloOnMap) toggleOverlay(selectedHalo, layerOn.anom && selectedSeg >= 0 && pointFocus.seg < 0);
    applyPointLayerVisibility();
  }

  // 异常段代表点：未定位到具体点时只展示选中段；点位联动时隐藏，避免与联动标记重叠
  function syncAnomMarkers() {
    anomMarkers.forEach(function (o) {
      var keep = layerOn.anom && pointFocus.seg < 0 && (selectedSeg < 0 || o._seg === selectedSeg);
      toggleOverlay(o, keep);
    });
  }

  function applyPointLayerVisibility() {
    pointOverlays.forEach(function (o) { toggleOverlay(o, layerOn.anom); });
  }

  // 清除右侧点明细与地图的点位联动覆盖物
  function clearPointFocus() {
    if (map && pointOverlays.length) {
      pointOverlays.forEach(function (o) { if (o) { try { map.remove(o); } catch (e) {} } });
    }
    pointOverlays = [];
    pointFocus.seg = -1;
    pointFocus.pt = -1;
    document.querySelectorAll('.csd-row.active').forEach(function (el) { el.classList.remove('active'); });
  }

  function setStatus(text, state) {
    var el = $('clean-status');
    if (!el) return;
    el.textContent = text || '';
    el.className = 'tp-snap-status' + (state ? ' ' + state : '');
  }

  // 用给定视野创建地图（仅首次）
  function ensureMap(view) {
    if (map) return;
    createdView = view;
    map = new AMap.Map('clean-amap', {
      zoom: view.zoom,
      center: [view.centerLng, view.centerLat],
      mapStyle: 'amap://styles/whitesmoke',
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
    map.on('click', function () {
      if (infoWindow) infoWindow.close();
    });
    map.on('zoomend', scheduleCleanDots);
    map.on('moveend', scheduleCleanDots);
  }

  // 视野变化后防抖重绘蓝点：只渲染当前视野内的点并按比例抽稀
  function scheduleCleanDots() {
    if (dotTimer) clearTimeout(dotTimer);
    dotTimer = setTimeout(function () {
      dotTimer = null;
      drawCleanDots();
    }, 140);
  }

  function removeCleanDots() {
    if (!cleanDots.length) return;
    if (map) {
      cleanDots.forEach(function (o) { if (o) { try { map.remove(o); } catch (e) {} } });
    }
    cleanDots = [];
  }

  // 未清洗（保留下来的）轨迹点：蓝色小圆点。
  // 采样点可能上万个，按当前视野过滤 + 等间隔抽稀到 DOT_TARGET 以内，保证流畅。
  function drawCleanDots() {
    removeCleanDots();
    if (!map || !mapReady || !layerOn.dots || !cleanPath.length) return;

    var bounds = null;
    try { bounds = map.getBounds(); } catch (e) {}
    var swLng, swLat, neLng, neLat;
    if (bounds && bounds.getSouthWest && bounds.getNorthEast) {
      var sw = bounds.getSouthWest(), ne = bounds.getNorthEast();
      swLng = sw.getLng(); swLat = sw.getLat(); neLng = ne.getLng(); neLat = ne.getLat();
    }
    var visible = [];
    for (var i = 0; i < cleanPath.length; i++) {
      var pt = cleanPath[i];
      if (!pt || pt.length < 2) continue;
      if (isFinite(swLng) &&
          (pt[0] < swLng || pt[0] > neLng || pt[1] < swLat || pt[1] > neLat)) continue;
      visible.push(pt);
    }
    if (!visible.length) return;

    var stride = Math.max(1, Math.ceil(visible.length / DOT_TARGET));
    for (var k = 0; k < visible.length; k += stride) {
      var dot = new AMap.CircleMarker({
        center: visible[k],
        radius: 2.4,
        fillColor: DOT_COLOR,
        fillOpacity: 0.95,
        strokeColor: '#FFFFFF',
        strokeWeight: 0.7,
        zIndex: 30,
        bubble: true
      });
      map.add(dot);
      cleanDots.push(dot);
    }
  }

  function whenMapReady(fn) {
    if (mapReady) { fn(); return; }
    pendingCallbacks.push(fn);
  }

  function load(id) {
    fileID = Number(id) || 0;
    if (!fileID) return;
    var seq = ++loadSeq;
    setStatus('加载中…', 'loading');

    fetch('/api/clean-compare?f=' + fileID, { cache: 'no-store' })
      .then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.json();
      })
      .then(function (data) {
        if (seq !== loadSeq) return;
        rawPath = data.rawPath || [];
        cleanPath = data.cleanPath || [];
        segments = data.segments || [];
        removedTotal = Number(data.removedTotal) || 0;
        var status = removedTotal > 0
          ? '原始 ' + (data.rawTotal || rawPath.length) + ' 点 → 清洗后 ' + (data.cleanTotal || cleanPath.length) +
            ' 点 · 剔除 ' + removedTotal + ' 个异常点'
          : '原始 ' + (data.rawTotal || rawPath.length) + ' 点 · 未发现异常点';

        var view = computeViewFromData();
        ensureMap(view);
        clearAll();
        function show() {
          if (seq !== loadSeq) return;
          applyView(view);
          drawAll();
          setStatus(status, removedTotal > 0 ? 'warn' : 'ok');
        }
        if (mapReady) show(); else whenMapReady(show);
      })
      .catch(function (e) {
        console.warn('[haul] clean-compare failed:', e);
        setStatus('对比数据加载失败', 'warn');
      });
  }

  function clearAll() {
    closeInfo();
    clearPointFocus();
    selectedSeg = -1;
    if (dotTimer) { clearTimeout(dotTimer); dotTimer = null; }
    removeCleanDots();
    if (selectedHalo && haloOnMap) { try { map.remove(selectedHalo); } catch (e) {} }
    haloOnMap = false;
    if (map) {
      var list = [rawLine, cleanLine].concat(segLines).concat(anomMarkers);
      list.forEach(function (o) { if (o) { try { map.remove(o); } catch (e) {} } });
    }
    rawLine = cleanLine = null;
    segLines = [];
    anomMarkers = [];
  }

  function closeInfo() {
    if (infoWindow) { try { infoWindow.close(); } catch (e) {} }
  }

  function drawAll() {
    if (!map) return;
    // 1) 清洗前原始轨迹（橙色，底层）
    if (rawPath.length > 1) {
      rawLine = new AMap.Polyline({
        path: rawPath,
        strokeColor: '#F59E0B',
        strokeWeight: 2.4,
        strokeOpacity: 0.95,
        lineJoin: 'round',
        lineCap: 'round',
        borderWeight: 0.8,
        borderColor: '#FFFFFF',
        zIndex: 10
      });
      map.add(rawLine);
      toggleOverlay(rawLine, layerOn.raw);
    }

    // 2) 异常偏离段（正红虚线，位于清洗后轨迹之下）
    segments.forEach(function (seg, i) {
      if (!seg.path || seg.path.length < 2) { segLines.push(null); return; }
      var line = new AMap.Polyline({
        path: seg.path,
        strokeColor: '#D71019',
        strokeWeight: 2.8,
        strokeOpacity: 0.95,
        strokeStyle: 'dashed',
        strokeDasharray: [6, 4],
        lineJoin: 'round',
        lineCap: 'round',
        borderWeight: 0.9,
        borderColor: '#FFFFFF',
        // 置于清洗后绿色轨迹下方，避免红色虚线盖住清洗后路线
        zIndex: 15
      });
      line.on('click', function () { focusSegment(i); });
      map.add(line);
      toggleOverlay(line, layerOn.anom);
      segLines.push(line);
    });

    // 3) 清洗后轨迹（翠绿）最后加入折线图层，确保始终盖在橙色原始轨迹与红色异常段之上
    if (cleanPath.length > 1) {
      cleanLine = new AMap.Polyline({
        path: cleanPath,
        strokeColor: '#0E9F6E',
        strokeWeight: 3.2,
        strokeOpacity: 1,
        lineJoin: 'round',
        lineCap: 'round',
        borderWeight: 1.2,
        borderColor: '#FFFFFF',
        zIndex: 28
      });
      map.add(cleanLine);
      toggleOverlay(cleanLine, layerOn.clean);
    }

    // 3.5) 未清洗的保留点（蓝色小圆点）
    drawCleanDots();

    // 4) 被剔除的异常点：每段只展示首点 / 偏离最大点 / 末点三个代表点，
    //    避免数千个标记点造成卡顿与视觉混乱（整段异常路径已由红色虚线标出）
    segments.forEach(function (seg, i) {
      (seg.markers || []).forEach(function (r) {
        var marker = new AMap.CircleMarker({
          center: [r.x, r.y],
          radius: 5,
          fillColor: '#D71019',
          fillOpacity: 1,
          strokeColor: '#FFFFFF',
          strokeWeight: 1.6,
          zIndex: 42,
          cursor: 'pointer'
        });
        marker._seg = i;
        marker.on('click', function (ev) {
          if (ev && ev.originEvent && ev.originEvent.stopPropagation) ev.originEvent.stopPropagation();
          selectSegment(i, false);
          openRemovedInfo(r);
        });
        map.add(marker);
        toggleOverlay(marker, layerOn.anom);
        anomMarkers.push(marker);
      });
    });
  }

  function openRemovedInfo(r) {
    if (!map) return;
    var html =
      '<div class="clean-info-win">' +
        '<div class="ciw-head"><b>异常点</b><span class="ciw-reason">' + esc(REASON_LABEL[r.reason] || r.reason) + '</span></div>' +
        '<div class="ciw-row"><span>时间</span>' + esc(r.t || '—') + '</div>' +
        '<div class="ciw-row"><span>速度</span>' + esc(r.speed) + ' 公里/时</div>' +
        '<div class="ciw-row"><span>里程表</span>' + Number(r.odo || 0).toFixed(1) + ' 公里</div>' +
        '<div class="ciw-row"><span>偏离可信点</span>' + Number(r.dev || 0).toFixed(0) + ' 米</div>' +
      '</div>';
    if (!infoWindow) infoWindow = new AMap.InfoWindow({ offset: new AMap.Pixel(0, -12), isCustom: false, autoMove: false });
    infoWindow.setContent(html);
    infoWindow.open(map, [r.x, r.y]);
  }

  function segmentAnchorPoint(seg) {
    if (!seg) return null;
    if (seg.markers && seg.markers.length) return [seg.markers[0].x, seg.markers[0].y];
    if (seg.path && seg.path.length) return seg.path[0];
    return null;
  }

  function clockOnly(s) {
    s = String(s || '');
    return s.length >= 19 ? s.slice(11, 19) : (s || '—');
  }

  function makePinMarker(role, label, pos, z) {
    return new AMap.Marker({
      position: pos,
      content: '<div class="clean-pin ' + role + '"><span class="clean-pin-label">' + esc(label) + '</span><i class="clean-pin-dot"></i></div>',
      offset: new AMap.Pixel(-14, -14),
      zIndex: z || 62,
      bubble: false,
      title: label
    });
  }

  // 地图信息窗：单个异常点及其可信参照点、判定计算过程
  function openPointInfo(p) {
    if (!map || !p) return;
    var html = '<div class="clean-info-win">' +
      '<div class="ciw-head"><b>异常点 #' + esc(p.seq) + '</b><span class="ciw-reason">' + esc(REASON_LABEL[p.reason] || p.reason) + '</span></div>' +
      '<div class="ciw-row"><span>时间</span>' + esc(p.time || '—') + '</div>' +
      '<div class="ciw-row"><span>速度 / 里程表</span>' + esc(p.speed) + ' km/h · ' + Number(p.odo || 0).toFixed(1) + ' km</div>' +
      '<div class="ciw-row"><span>偏离可信点</span>' + Number(p.dev || 0).toFixed(0) + ' 米</div>';
    if (p.anchorSeq >= 0) {
      html += '<div class="ciw-row ciw-anchor"><span>可信点 #' + esc(p.anchorSeq) + '</span>' +
        esc(clockOnly(p.anchorTime)) + ' · ' + esc(p.anchorSpeed) + ' km/h · ' + Number(p.anchorOdo || 0).toFixed(1) + ' km</div>';
    }
    if (p.calc && p.calc.length) {
      html += '<div class="ciw-calc">' + p.calc.map(function (line) {
        return '<div class="ciw-calc-line">' + esc(line) + '</div>';
      }).join('') + '</div>';
    }
    html += '</div>';
    if (!infoWindow) infoWindow = new AMap.InfoWindow({ offset: new AMap.Pixel(0, -42), isCustom: false, autoMove: false });
    infoWindow.setContent(html);
    infoWindow.open(map, [Number(p.lng), Number(p.lat)]);
  }

  // 点击右侧异常点：地图上显示该异常点与其判定参照的可信定位点
  function focusPoint(segIndex, pointIndex) {
    if (!map) return;
    if (!(segIndex >= 0 && segIndex < segments.length)) return;
    var seg = segments[segIndex];
    var p = seg && seg.points ? seg.points[pointIndex] : null;
    if (!p) return;
    if (!mapReady) {
      whenMapReady(function () { focusPoint(segIndex, pointIndex); });
      return;
    }
    // 复用异常段选中逻辑（高亮红色偏离段并同步右侧选中态）
    selectSegment(segIndex, false);
    clearPointFocus();
    closeInfo();
    if (selectedHalo && haloOnMap) { try { selectedHalo.hide(); } catch (e) {} }
    pointFocus.seg = segIndex;
    pointFocus.pt = pointIndex;
    syncAnomMarkers();
    var row = document.querySelector('.csd-row[data-seg="' + segIndex + '"][data-pt="' + pointIndex + '"]');
    if (row) row.classList.add('active');

    var anomPos = [Number(p.lng), Number(p.lat)];
    var hasAnchor = p.anchorSeq >= 0 && isFinite(p.anchorLng) && isFinite(p.anchorLat) &&
      (p.anchorLng !== 0 || p.anchorLat !== 0);
    var anchorPos = hasAnchor ? [Number(p.anchorLng), Number(p.anchorLat)] : null;
    if (hasAnchor) {
      var link = new AMap.Polyline({
        path: [anchorPos, anomPos],
        strokeColor: '#B91C1C',
        strokeWeight: 2.2,
        strokeOpacity: 0.95,
        strokeStyle: 'solid',
        lineJoin: 'round',
        lineCap: 'round',
        borderWeight: 1.2,
        borderColor: '#FFFFFF',
        zIndex: 58
      });
      map.add(link);
      pointOverlays.push(link);

      var distText = '位移 ' + Math.round(Number(p.dev) || 0) + ' m';
      if (p.reason === 'jump') distText += ' · 时间差 ' + Math.round(Number(p.deltaS) || 0) + ' s';
      var dLabel = new AMap.Marker({
        position: [(anchorPos[0] + anomPos[0]) / 2, (anchorPos[1] + anomPos[1]) / 2],
        content: '<div class="clean-pin-dist">' + esc(distText) + '</div>',
        offset: new AMap.Pixel(0, 0),
        zIndex: 59,
        bubble: false
      });
      map.add(dLabel);
      pointOverlays.push(dLabel);

      var aPin = makePinMarker('anchor', '可信点 #' + p.anchorSeq, anchorPos, 61);
      aPin.on('click', function () { openPointInfo(p); });
      map.add(aPin);
      pointOverlays.push(aPin);
    }
    var xPin = makePinMarker('anom', '异常点 #' + p.seq, anomPos, 63);
    xPin.on('click', function () { openPointInfo(p); });
    map.add(xPin);
    pointOverlays.push(xPin);

    applyPointLayerVisibility();
    var pts = hasAnchor ? [anchorPos, anomPos] : [anomPos];
    var box = boundsOfCoords(pts, 0.2);
    if (box) focusBox(box, 18);
  }

  function openSegmentInfo(seg) {
    if (!map || !seg) return;
    var pos = segmentAnchorPoint(seg);
    if (!pos) return;
    var html =
      '<div class="clean-info-win">' +
        '<div class="ciw-head"><b>异常段 #' + (seg.id + 1) + '</b><span class="ciw-reason">' + esc(REASON_LABEL[seg.reason] || seg.reason) + '</span></div>' +
        '<div class="ciw-row"><span>时间</span>' + ((seg.startTime || seg.endTime) ? esc(seg.startTime || '—') + ' → ' + esc(seg.endTime || '—') : '—') + '</div>' +
        '<div class="ciw-row"><span>异常点</span>' + esc(seg.count) + ' 个</div>' +
        '<div class="ciw-row"><span>最大偏离</span>' + Number(seg.maxDev || 0).toFixed(0) + ' 米</div>' +
      '</div>';
    if (!infoWindow) infoWindow = new AMap.InfoWindow({ offset: new AMap.Pixel(0, -12), isCustom: false, autoMove: false });
    infoWindow.setContent(html);
    infoWindow.open(map, pos);
  }

  function selectSegment(i, fit) {
    clearPointFocus();
    selectedSeg = (i >= 0 && i < segments.length) ? i : -1;
    // 高亮选中段，其余异常段降低不透明度
    segLines.forEach(function (line, idx) {
      if (!line) return;
      try {
        if (selectedSeg < 0) {
          line.setOptions({ strokeColor: '#D71019', strokeWeight: 2.8, strokeOpacity: 0.95, zIndex: 15 });
        } else if (idx === selectedSeg) {
          line.setOptions({ strokeColor: '#FF1A24', strokeWeight: 4.4, strokeOpacity: 1, zIndex: 26 });
        } else {
          line.setOptions({ strokeColor: '#D71019', strokeWeight: 2.4, strokeOpacity: 0.2, zIndex: 15 });
        }
      } catch (e) {}
    });
    document.querySelectorAll('.clean-seg-wrap').forEach(function (el) {
      var on = Number(el.dataset.seg) === selectedSeg;
      el.classList.toggle('selected', on);
      if (on) { try { el.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
    });
    // 标记点随选中状态显隐（仅保留选中段的代表点）
    syncAnomMarkers();
    if (selectedSeg < 0) {
      if (selectedHalo && haloOnMap) { try { selectedHalo.hide(); } catch (e) {} }
      return;
    }
    var seg = segments[selectedSeg];
    var pos = segmentAnchorPoint(seg);
    if (pos) {
      if (!selectedHalo) {
        selectedHalo = new AMap.Marker({
          position: pos,
          offset: new AMap.Pixel(-15, -15),
          content: '<div class="clean-focus-ring"></div>',
          zIndex: 55,
          bubble: false
        });
      } else {
        selectedHalo.setPosition(pos);
      }
      if (!haloOnMap) { map.add(selectedHalo); haloOnMap = true; }
      selectedHalo.show();
      if (fit && seg.path && seg.path.length) {
        // 聚焦到异常段本身，保证偏离路径清晰可见
        var box = boundsOfCoords(seg.path, 0.02);
        focusBox(box, 17);
      }
      openSegmentInfo(seg);
    }
  }

  // 点击异常段右侧 > 展开/收起该段全部异常点明细
  function toggleSegDetail(i) {
    var panel = $('clean-seg-detail-' + i);
    if (!panel) return;
    var btn = document.querySelector('.clean-seg-toggle[aria-controls="clean-seg-detail-' + i + '"]');
    var open = panel.hasAttribute('hidden');
    if (open) panel.removeAttribute('hidden'); else panel.setAttribute('hidden', '');
    if (btn) btn.setAttribute('aria-expanded', open ? 'true' : 'false');
  }

  // 供右侧异常段列表调用
  function focusSegment(i) {
    if (!map) return;
    if (!(i >= 0 && i < segments.length)) return;
    if (!mapReady) {
      whenMapReady(function () { focusSegment(i); });
      return;
    }
    selectSegment(i, true);
  }

  function boundsOfCoords(coords, padRatio) {
    var minLng = Infinity, maxLng = -Infinity, minLat = Infinity, maxLat = -Infinity;
    for (var i = 0; i < coords.length; i++) {
      var x = coords[i][0], y = coords[i][1];
      if (x < minLng) minLng = x;
      if (x > maxLng) maxLng = x;
      if (y < minLat) minLat = y;
      if (y > maxLat) maxLat = y;
    }
    if (!isFinite(minLng)) return null;
    var padLng = Math.max((maxLng - minLng) * (padRatio || 0), 0.002);
    var padLat = Math.max((maxLat - minLat) * (padRatio || 0), 0.002);
    return { minLng: minLng - padLng, maxLng: maxLng + padLng, minLat: minLat - padLat, maxLat: maxLat + padLat };
  }

  function computeViewFromBox(box, opts) {
    opts = opts || {};
    var el = $('clean-amap');
    var W = (el && el.clientWidth) || 1200;
    var H = (el && el.clientHeight) || 700;
    var inset = opts.inset || { left: 336, right: 396, top: 76, bottom: 56 };
    var availW = Math.max(220, W - inset.left - inset.right);
    var availH = Math.max(180, H - inset.top - inset.bottom);
    var spanLng = Math.max(box.maxLng - box.minLng, 1e-5);
    var spanLat = Math.max(box.maxLat - box.minLat, 1e-5);
    var pad = 1.12;
    var zLng = Math.log2(360 * availW / (256 * spanLng * pad));
    var zLat = Math.log2(360 * availH / (256 * spanLat * pad));
    var maxZoom = opts.maxZoom || 17;
    // 向下取整：保证异常段（锚点、被剔除点、回归点）全部落在可视范围内
    var zoom = Math.floor(Math.min(zLng, zLat));
    zoom = Math.max(4, Math.min(maxZoom, zoom));
    var centerLng = (box.minLng + box.maxLng) / 2;
    var centerLat = (box.minLat + box.maxLat) / 2;
    var degPerPx = 360 / (256 * Math.pow(2, zoom));
    var shiftX = (inset.left - inset.right) / 2;
    var shiftY = (inset.top - inset.bottom) / 2;
    centerLng -= shiftX * degPerPx;
    centerLat += shiftY * degPerPx;
    return { centerLng: centerLng, centerLat: centerLat, zoom: zoom };
  }

  function computeViewFromData() {
    var coords = cleanPath.concat(rawPath);
    var box = boundsOfCoords(coords, 0.08);
    if (!box) {
      return { centerLng: 116.4, centerLat: 39.9, zoom: 12 };
    }
    return computeViewFromBox(box, { maxZoom: 17 });
  }

  function focusBox(box, maxZoom) {
    if (!map || !box) return;
    var view = computeViewFromBox(box, { maxZoom: maxZoom || 17 });
    // 立即定位（immediately=true）：地图默认动画期间若再次触发缩放（连续点击不同异常段、
    // 刚 refit 或页面刚加载），新旧动画会互相覆盖/吞掉，导致第一次点击定位不准。
    map.setZoomAndCenter(view.zoom, [view.centerLng, view.centerLat], true);
  }

  function applyView(view) {
    if (!map) return;
    if (createdView && createdView.zoom === view.zoom &&
        createdView.centerLng === view.centerLng &&
        createdView.centerLat === view.centerLat) {
      createdView = null;
      return;
    }
    map.setZoomAndCenter(view.zoom, [view.centerLng, view.centerLat], true);
  }

  function refit() {
    if (!map || (!rawPath.length && !cleanPath.length)) return;
    applyView(computeViewFromData());
    selectSegment(-1, false);
    closeInfo();
  }

  window.haulClean = {
    load: load,
    focusSegment: focusSegment,
    focusPoint: focusPoint,
    toggleSegDetail: toggleSegDetail,
    refit: refit,
    debug: function () {
      return {
        fileID: fileID,
        rawPath: rawPath.length,
        cleanPath: cleanPath.length,
        removedTotal: removedTotal,
        segments: segments.length,
        selectedSeg: selectedSeg,
        pointFocus: {
          seg: pointFocus.seg,
          pt: pointFocus.pt,
          overlays: pointOverlays.length,
          activeRows: document.querySelectorAll('.csd-row.active').length
        },
        overlays: {
          polylines: (rawLine ? 1 : 0) + (cleanLine ? 1 : 0) + segLines.filter(Boolean).length,
          markers: anomMarkers.length,
          cleanDots: cleanDots.length
        }
      };
    }
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();

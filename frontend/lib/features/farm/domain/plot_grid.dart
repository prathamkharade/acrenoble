import 'dart:typed_data';
import 'dart:ui';

/// A plot's plants as packed parallel arrays (backend structure.Packed, RULES §8).
/// One entry per occupied cell, sorted by row then position. Kept as typed
/// lists so a 50k-plant plot costs ~1 MB and paints without per-cell objects.
class PackedGrid {
  PackedGrid({
    required this.plotId,
    required this.version,
    required this.layout,
    required this.ids,
    required this.row,
    required this.pos,
    required this.kind,
    required this.status,
    required this.health,
    required this.variety,
    required this.varieties,
    required this.flagged,
  }) {
    _index();
  }

  final String plotId;
  final int version;
  final Map<String, dynamic> layout;
  final List<String> ids;
  final Int32List row, pos, variety;
  final Int8List kind, status, health;
  final List<String> varieties;
  final Set<int> flagged;

  // Row index: rows are 1-based; rowStart[r] = first index of row r, rowStart[r+1] = end.
  late Int32List rowStart;
  late int rows;
  late int maxPos;

  static const kTree = 0, kVacant = 1, kBlocked = 2;
  static const sAlive = 0, sSick = 1, sDead = 2;

  int get length => ids.length;
  bool get stagger => layout['stagger'] == true;
  String get codePrefix => layout['code_prefix'] as String? ?? '';
  bool get snake => layout['numbering'] == 'snake';

  void _index() {
    rows = 0;
    maxPos = 0;
    for (var i = 0; i < length; i++) {
      if (row[i] > rows) rows = row[i];
      if (pos[i] > maxPos) maxPos = pos[i];
    }
    rowStart = Int32List(rows + 2);
    var r = 1;
    for (var i = 0; i <= length; i++) {
      final cur = i < length ? row[i] : rows + 1;
      while (r <= cur && r <= rows + 1) {
        rowStart[r] = i;
        r++;
      }
    }
  }

  /// Index of the plant at (r, p) or -1. Binary search inside the row.
  int indexAt(int r, int p) {
    if (r < 1 || r > rows) return -1;
    var lo = rowStart[r], hi = rowStart[r + 1] - 1;
    while (lo <= hi) {
      final mid = (lo + hi) >> 1;
      final v = pos[mid];
      if (v == p) return mid;
      if (v < p) {
        lo = mid + 1;
      } else {
        hi = mid - 1;
      }
    }
    return -1;
  }

  /// Display code of plant i (server format prefix-Rrr-ppp, snake numbering on even rows).
  String code(int i) {
    final r = row[i];
    var n = pos[i];
    if (snake && r.isEven) n = (rowStart[r + 1] - rowStart[r]) - n + 1;
    return '$codePrefix-R${'$r'.padLeft(2, '0')}-${'$n'.padLeft(3, '0')}';
  }

  /// Top-left of cell i in grid units (1 unit = one plant spacing). Stagger offsets even rows by half.
  Offset cellOrigin(int r, int p) => Offset(p - 1 + (stagger && r.isEven ? 0.5 : 0), (r - 1).toDouble());

  Size get extent => Size(maxPos + (stagger ? 0.5 : 0), rows.toDouble());

  /// Indexes whose cells intersect [rect] (grid units): drag-rectangle selection.
  Iterable<int> inRect(Rect rect) sync* {
    final r0 = rect.top.floor() + 1, r1 = rect.bottom.ceil();
    for (var r = r0 < 1 ? 1 : r0; r <= r1 && r <= rows; r++) {
      for (var i = rowStart[r]; i < rowStart[r + 1]; i++) {
        final o = cellOrigin(r, pos[i]);
        if (o.dx + 1 > rect.left && o.dx < rect.right) yield i;
      }
    }
  }

  Iterable<int> inRow(int r) sync* {
    if (r < 1 || r > rows) return;
    for (var i = rowStart[r]; i < rowStart[r + 1]; i++) {
      yield i;
    }
  }

  Iterable<int> inColumn(int p) sync* {
    for (var r = 1; r <= rows; r++) {
      final i = indexAt(r, p);
      if (i >= 0) yield i;
    }
  }

  Iterable<int> where(bool Function(int i) test) sync* {
    for (var i = 0; i < length; i++) {
      if (test(i)) yield i;
    }
  }

  // Plant stats (GET /v1/plots/:id/plant-stats, M10c-B6): yield kg this year and days since the last done task.
  // -1 = no value. Loaded on demand when the user colours by yield or last activity.
  Float32List? yieldKg;
  Int32List? daysSince;
  List<double> _sortedYield = const []; // yields of the plants that have one, ascending

  void applyStats(Map<String, dynamic> j) {
    final y = Float32List(length)..fillRange(0, length, -1);
    final d = Int32List(length)..fillRange(0, length, -1);
    final at = {for (var i = 0; i < length; i++) ids[i]: i};
    final sids = (j['ids'] as List? ?? const []).cast<String>();
    final ys = j['yield_kg'] as List? ?? const [];
    final ds = j['days_since_done'] as List? ?? const [];
    for (var k = 0; k < sids.length; k++) {
      final i = at[sids[k]];
      if (i == null) continue;
      if (k < ys.length && ys[k] != null) y[i] = (ys[k] as num).toDouble();
      if (k < ds.length && ds[k] != null) d[i] = (ds[k] as num).toInt();
    }
    _sortedYield = [for (final v in y) if (v >= 0) v.toDouble()]..sort();
    yieldKg = y;
    daysSince = d;
  }

  /// Yield bucket 0 (lowest fifth) … 4 (highest) by rank among plants with a yield, -1 = none.
  int yieldBucket(int i) {
    final y = yieldKg;
    if (y == null || y[i] < 0) return -1;
    final v = y[i];
    var lo = 0, hi = _sortedYield.length; // first index with value >= v = how many plants yield less
    while (lo < hi) {
      final mid = (lo + hi) >> 1;
      if (_sortedYield[mid] < v) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    return lo * 5 ~/ _sortedYield.length;
  }

  /// Last-activity bucket: 4 = this week, 3 = this month, 2 = 3 months, 1 = 6 months, 0 = older; -1 = never.
  int recentBucket(int i) {
    final d = daysSince;
    if (d == null || d[i] < 0) return -1;
    final n = d[i];
    return n <= 7 ? 4 : n <= 30 ? 3 : n <= 90 ? 2 : n <= 180 ? 1 : 0;
  }

  /// Applies a bulk action locally (optimistic; the server answer replaces it on refresh).
  void apply(String action, Iterable<int> idx, {String? varietyId}) {
    var v = -1;
    if (varietyId != null) {
      v = varieties.indexOf(varietyId);
      if (v < 0) {
        varieties.add(varietyId);
        v = varieties.length - 1;
      }
    }
    for (final i in idx) {
      switch (action) {
        case 'vacant' || 'removed':
          kind[i] = kVacant;
        case 'blocked':
          kind[i] = kBlocked;
        case 'dead':
          status[i] = sDead;
        case 'sick':
          status[i] = sSick;
        case 'alive':
          status[i] = sAlive;
        case 'replant':
          kind[i] = kTree;
          status[i] = sAlive;
          if (v >= 0) variety[i] = v;
        case 'set_variety':
          if (v >= 0) variety[i] = v;
      }
    }
  }

  factory PackedGrid.fromJson(Map<String, dynamic> j) {
    Int32List i32(String k) => Int32List.fromList((j[k] as List? ?? const []).cast<num>().map((e) => e.toInt()).toList());
    Int8List i8(String k) => Int8List.fromList((j[k] as List? ?? const []).cast<num>().map((e) => e.toInt()).toList());
    return PackedGrid(
      plotId: j['plot_id'] as String,
      version: (j['plants_version'] as num?)?.toInt() ?? 0,
      layout: (j['layout'] as Map?)?.cast<String, dynamic>() ?? const {},
      ids: (j['ids'] as List? ?? const []).cast<String>(),
      row: i32('row'),
      pos: i32('pos'),
      kind: i8('kind'),
      status: i8('status'),
      health: i8('health'),
      variety: i32('variety'),
      varieties: List<String>.of((j['varieties'] as List? ?? const []).cast<String>()),
      flagged: (j['flagged'] as List? ?? const []).cast<num>().map((e) => e.toInt()).toSet(),
    );
  }

  Map<String, dynamic> toJson() => {
    'plot_id': plotId,
    'plants_version': version,
    'layout': layout,
    'ids': ids,
    'row': row,
    'pos': pos,
    'kind': kind,
    'status': status,
    'health': health,
    'variety': variety,
    'varieties': varieties,
    'flagged': flagged.toList(),
  };
}

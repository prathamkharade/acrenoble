import 'dart:ui' as ui;

import 'package:app/core/offline/outbox.dart';
import 'package:app/features/farm/application/farm_controllers.dart';
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/farm/domain/plot_grid.dart';
import 'package:app/features/farm/domain/treemap.dart';
import 'package:app/features/farm/presentation/farm_map_page.dart';
import 'package:app/features/farm/presentation/grid_painter.dart';
import 'package:app/features/farm/presentation/plot_grid_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

/// rows × perRow grid as the server packs it (all alive trees, no variety).
PackedGrid packed(int rows, int perRow, {bool stagger = false}) {
  final n = rows * perRow;
  return PackedGrid.fromJson({
    'plot_id': 'p1',
    'plants_version': 1,
    'layout': {'rows': rows, 'per_row': perRow, 'code_prefix': 'B1-F1-P1', 'stagger': stagger},
    'ids': [for (var i = 0; i < n; i++) 'id$i'],
    'row': [
      for (var r = 1; r <= rows; r++)
        for (var p = 1; p <= perRow; p++) r,
    ],
    'pos': [
      for (var r = 1; r <= rows; r++)
        for (var p = 1; p <= perRow; p++) p,
    ],
    'kind': List.filled(n, 0),
    'status': List.filled(n, 0),
    'health': List.filled(n, -1),
    'variety': List.filled(n, -1),
    'varieties': <String>[],
    'flagged': <int>[],
  });
}

class _FakeRepo extends FarmRepository {
  _FakeRepo(this.grid) : super(Dio(), Outbox(Dio()));
  final PackedGrid grid;
  final calls = <(List<String>, String)>[];

  @override
  Future<PackedGrid> plants(String plotId) async => grid;

  @override
  Future<bool> bulk(String plotId, List<String> ids, String action, {String? blockedReason, String? varietyId, String? plantedOn}) async {
    calls.add((ids, action));
    return true;
  }
}

void main() {
  group('treemap', () {
    test('rects fill the bounds in proportion to weight', () {
      const b = Rect.fromLTWH(0, 0, 100, 50);
      final rs = squarify([3, 1, 1], b);
      expect(rs, hasLength(3));
      final area = rs.fold<double>(0, (a, r) => a + r.width * r.height);
      expect(area, closeTo(5000, 0.01));
      expect(rs[0].width * rs[0].height, closeTo(3000, 0.01));
      for (final r in rs) {
        expect(b.inflate(0.001).contains(r.topLeft) && b.inflate(0.001).contains(r.bottomRight), isTrue);
      }
    });

    test('missing areas count as average', () {
      final rs = squarify([0, 0], const Rect.fromLTWH(0, 0, 10, 10));
      expect(rs[0].width * rs[0].height, closeTo(50, 0.01));
    });

    test('point in polygon and snapping', () {
      final sq = rectPoly(const Rect.fromLTWH(0, 0, 10, 10));
      expect(polyContains(sq, const Offset(5, 5)), isTrue);
      expect(polyContains(sq, const Offset(15, 5)), isFalse);
      expect(snap(const Offset(14, 26), 10), const Offset(10, 30));
    });
  });

  group('packed grid', () {
    test('index, codes, rect/row/column selection', () {
      final g = packed(4, 5);
      expect(g.rows, 4);
      expect(g.indexAt(2, 3), 7);
      expect(g.indexAt(5, 1), -1);
      expect(g.code(7), 'B1-F1-P1-R02-003');
      expect(g.inRow(3).toList(), [10, 11, 12, 13, 14]);
      expect(g.inColumn(1).toList(), [0, 5, 10, 15]);
      expect(g.inRect(const Rect.fromLTRB(0.5, 0.5, 2.5, 1.5)).toSet(), {0, 1, 2, 5, 6, 7});
    });

    test('optimistic bulk apply', () {
      final g = packed(1, 3);
      g.apply('dead', [0]);
      g.apply('removed', [1]);
      g.apply('replant', [1], varietyId: 'v9');
      expect(g.status[0], PackedGrid.sDead);
      expect(g.kind[1], PackedGrid.kTree);
      expect(g.varieties[g.variety[1]], 'v9');
    });
  });

  test('map places undrawn blocks as a treemap inside the canvas', () {
    final layout = FarmLayout.fromJson({
      'farm': {
        'id': 'f',
        'name': 'F',
        'canvas': {'w': 1000, 'h': 1000, 'grid': 10},
        'layout_version': 1,
      },
      'blocks': [
        {'id': 'b1', 'name': 'A', 'area_m2': 3000},
        {
          'id': 'b2',
          'name': 'B',
          'area_m2': 1000,
          'shape': [
            [0, 0],
            [10, 0],
            [10, 10],
          ],
        },
        {'id': 'b3', 'name': 'C', 'area_m2': 1000},
      ],
      'fields': [],
      'plots': [],
      'features': [],
    });
    final shapes = placeShapes(LayoutState(base: layout));
    expect(shapes.map((s) => s.auto), [true, false, true]);
    expect(
      polyBounds(shapes[0].pts).width * polyBounds(shapes[0].pts).height,
      greaterThan(polyBounds(shapes[2].pts).width * polyBounds(shapes[2].pts).height),
    );
  });

  // Performance budget (APP.md M2): a 50k-plant plot must render and pan at ≥ 50 fps,
  // i.e. a frame's paint work must stay well under 20 ms. This measures the painter's
  // own CPU work per pan frame on the test machine at three zoom levels.
  test('50k-plant plot paints within the 50 fps frame budget while panning', () {
    final g = packed(250, 200);
    final tc = TransformationController();
    final scheme = ColorScheme.fromSeed(seedColor: const Color(0xFF2E7D32));
    const view = Size(400, 800); // phone viewport
    for (final zoom in [1.0, 0.25, 0.05]) {
      final painter = PlotGridPainter(
        grid: g,
        selected: const {},
        colourBy: ColourBy.status,
        palette: GridPalette(scheme),
        cell: 24,
        transform: tc,
        viewportSize: view,
        tick: 0,
      );
      final sw = Stopwatch();
      const frames = 60;
      for (var f = 0; f < frames; f++) {
        tc.value = Matrix4.identity()
          ..translateByDouble(-f * 15.0, -f * 30.0, 0, 1)
          ..scaleByDouble(zoom, zoom, 1, 1);
        final rec = ui.PictureRecorder();
        sw.start();
        painter.paint(Canvas(rec), const Size(200 * 24, 250 * 24));
        sw.stop();
        rec.endRecording().dispose();
      }
      final perFrame = sw.elapsedMicroseconds / frames / 1000;
      // ignore: avoid_print
      print('zoom $zoom: ${perFrame.toStringAsFixed(2)} ms/frame');
      expect(perFrame, lessThan(12), reason: 'zoom $zoom');
    }
  });

  testWidgets('select a row and mark it dead (bulk via the repository)', (t) async {
    final repo = _FakeRepo(packed(3, 4));
    await t.pumpWidget(
      ProviderScope(
        overrides: [farmRepositoryProvider.overrideWithValue(repo)],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: PlotGridPage(plotId: 'p1', title: 'P1'),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('plot-grid')), findsOneWidget);
    expect(find.text('Vacant'), findsOneWidget, reason: 'legend is shown');

    // long-press the first cell → select whole row
    final grid = t.getTopLeft(find.byKey(const Key('plot-grid')));
    await t.longPressAt(grid + const Offset(12, 12));
    await t.pumpAndSettle();
    await t.tap(find.text('Select whole row'));
    await t.pumpAndSettle();
    expect(find.text('Act on 4 selected'), findsOneWidget);

    await t.tap(find.byKey(const Key('bulk-actions')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-dead')));
    await t.pumpAndSettle();
    expect(repo.calls.single.$1, ['id0', 'id1', 'id2', 'id3']);
    expect(repo.calls.single.$2, 'dead');
    expect(repo.grid.status[0], PackedGrid.sDead);
  });
}

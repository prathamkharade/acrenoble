// Frame timing on a device (TODO 13, M10c-B9): a 50k-plant plot (200 rows × 250) panned and zoomed in
// profile mode. Run on the emulator or a phone:
//   flutter drive --profile -d <device> --driver=test_driver/perf_driver.dart --target=integration_test/perf_grid_test.dart
// The driver writes build/perf/grid_pan.timeline_summary.json; this test prints the numbers and fails when the
// UI thread (build) misses the 20 ms budget (50 fps) on more than 10 % of frames. Raster time is printed, not
// checked: the emulator draws with a software GPU, so it says nothing about a real phone's GPU.
import 'package:app/core/offline/outbox.dart';
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/farm/domain/plot_grid.dart';
import 'package:app/features/farm/presentation/plot_grid_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const _rows = 200, _perRow = 250;

PackedGrid _grid() {
  const n = _rows * _perRow;
  return PackedGrid.fromJson({
    'plot_id': 'p1',
    'plants_version': 1,
    'layout': {'rows': _rows, 'per_row': _perRow, 'code_prefix': 'B1-F1-P1', 'stagger': false},
    'ids': [for (var i = 0; i < n; i++) 'id$i'],
    'row': [
      for (var r = 1; r <= _rows; r++)
        for (var p = 1; p <= _perRow; p++) r,
    ],
    'pos': [
      for (var r = 1; r <= _rows; r++)
        for (var p = 1; p <= _perRow; p++) p,
    ],
    'kind': List.filled(n, 0),
    'status': [for (var i = 0; i < n; i++) i % 97 == 0 ? 2 : 0],
    'health': [for (var i = 0; i < n; i++) i % 5 - 1],
    'variety': [for (var i = 0; i < n; i++) i % 3 == 0 ? 0 : -1],
    'varieties': <String>['v1'],
    'flagged': <int>[for (var i = 0; i < n; i += 503) i],
  });
}

class _Repo extends FarmRepository {
  _Repo(this.grid) : super(Dio(), Outbox(Dio()));
  final PackedGrid grid;
  @override
  Future<PackedGrid> plants(String plotId) async => grid;
}

void main() {
  final binding = IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('50k-plant plot pans and zooms within the 50 fps build budget', (t) async {
    await t.pumpWidget(
      ProviderScope(
        overrides: [farmRepositoryProvider.overrideWithValue(_Repo(_grid()))],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: PlotGridPage(plotId: 'p1', title: 'North orchard › F1 › P1'),
        ),
      ),
    );
    await t.pumpAndSettle();
    final grid = find.byKey(const Key('plot-grid'));
    expect(grid, findsOneWidget);
    final c = t.getCenter(grid);

    // Real frame timings from the engine (build = UI thread, raster = GPU thread), as watchPerformance
    // reports them, but without its VM-service timeline (not reachable from the device in this setup).
    final timings = <FrameTiming>[];
    void onTimings(List<FrameTiming> x) => timings.addAll(x);
    SchedulerBinding.instance.addTimingsCallback(onTimings);
    for (var i = 0; i < 6; i++) {
      // pan in four directions, then a pinch-zoom in and out
      for (final d in const [Offset(-300, 0), Offset(0, -300), Offset(300, 0), Offset(0, 300)]) {
        await t.timedDragFrom(c, d, const Duration(milliseconds: 500));
        await t.pump(const Duration(milliseconds: 100));
      }
      final a = await t.startGesture(c - const Offset(40, 0));
      final b = await t.startGesture(c + const Offset(40, 0), pointer: 7);
      for (var s = 0; s < 20; s++) {
        final k = i.isEven ? 6.0 : -3.0;
        await a.moveBy(Offset(-k, 0));
        await b.moveBy(Offset(k, 0));
        await t.pump(const Duration(milliseconds: 16));
      }
      await a.up();
      await b.up();
      await t.pumpAndSettle();
    }
    await t.pump(const Duration(seconds: 1)); // timings arrive in batches
    SchedulerBinding.instance.removeTimingsCallback(onTimings);
    expect(timings, isNotEmpty);
    binding.reportData = {'grid_pan': FrameTimingSummarizer(timings).summary};
    final s = (binding.reportData!['grid_pan'] as Map).cast<String, dynamic>();
    debugPrint(
      'PERF grid_pan: frames=${s['frame_count']} '
      'build avg=${s['average_frame_build_time_millis']} p90=${s['90th_percentile_frame_build_time_millis']} '
      'p99=${s['99th_percentile_frame_build_time_millis']} worst=${s['worst_frame_build_time_millis']} '
      'missed build budget=${s['missed_frame_build_budget_count']} · '
      'raster avg=${s['average_frame_rasterizer_time_millis']} p90=${s['90th_percentile_frame_rasterizer_time_millis']} '
      'missed raster budget=${s['missed_frame_rasterizer_budget_count']}',
    );
    expect(s['90th_percentile_frame_build_time_millis'] as num, lessThan(20), reason: 'UI thread p90 within 20 ms');
  });
}

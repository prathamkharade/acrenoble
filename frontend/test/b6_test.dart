// M10c-B6 farm & work: offline tasks in Today, shape editing helpers, plant stats colouring, schedule rule
// labels, weather incident text, task edit and stage log writes.

import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/farm/domain/plot_grid.dart';
import 'package:app/features/farm/domain/treemap.dart';
import 'package:app/features/records/presentation/records_page.dart' show weatherSummary;
import 'package:app/features/work/application/work_controllers.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/features/work/presentation/batch_page.dart';
import 'package:app/features/work/presentation/schedule_form.dart' show ruleLabel;
import 'package:app/features/work/presentation/task_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/widgets/photo_strip.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Repo extends WorkRepository {
  _Repo() : super(Dio(), Outbox(Dio()));
  final patches = <Map<String, dynamic>>[];
  final records = <(String, Map<String, dynamic>)>[];

  @override
  Future<WorkRow> get(String table, String id) async =>
      WorkRow({'id': id, 'title': 'Weed P1', 'type': 't1', 'status': 'todo', 'priority': 'normal', 'version': 4});
  @override
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
    patches.add({...changes, '_version': row.version});
    return WorkRow({...row.json, ...changes, 'version': row.version + 1});
  }

  @override
  Future<Map<String, dynamic>> lines(String activityId) async => {'labour': [], 'machine': [], 'resources': []};
  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    records.add((table, body));
    return WorkRow({'id': 'x', ...body, '_pending': true});
  }

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => const [];
}

class _Farm extends FarmRepository {
  _Farm() : super(Dio(), Outbox(Dio()));
  @override
  Future<List<Map<String, dynamic>>> lookups(String key) async => [
    {
      'id': 't1',
      'code': 'weeding',
      'labels': {'en': 'Weeding'},
    },
    {
      'id': 'g1',
      'code': 'flowering',
      'labels': {'en': 'Flowering'},
    },
  ];
}

class _NoPhotos extends AttachmentsRepository {
  _NoPhotos() : super(Dio());
  @override
  Future<List<Map<String, dynamic>>> list(String entity, String id) async => const [];
}

class _Owner extends OrgAccessController {
  @override
  Future<OrgAccess> build() async => const OrgAccess(isOwner: true);
}

Widget _app(_Repo repo, Widget home) => ProviderScope(
  overrides: [
    workRepositoryProvider.overrideWithValue(repo),
    farmRepositoryProvider.overrideWithValue(_Farm()),
    attachmentsRepositoryProvider.overrideWithValue(_NoPhotos()),
    orgAccessProvider.overrideWith(_Owner.new),
  ],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

WorkRow _task(String id, String? due, {String status = 'todo'}) =>
    WorkRow({'id': id, 'status': status, 'due_at': ?due, '_pending': true});

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('b6').path));

  test('offline-created tasks appear in Today by due date (TODO 18)', () {
    final now = DateTime(2026, 12, 7, 9);
    final server = TodayData.fromJson({
      'date': '2026-12-07',
      'overdue': [
        {'id': 's1', 'status': 'todo'},
      ],
      'due_today': [],
    });
    final d = withPending(server, [
      _task('p-today', DateTime(2026, 12, 7, 18).toUtc().toIso8601String()),
      _task('p-late', DateTime(2026, 12, 5, 18).toUtc().toIso8601String()),
      _task('p-none', null),
      _task('p-later', DateTime(2026, 12, 9, 18).toUtc().toIso8601String()),
      _task('p-done', null, status: 'done'),
      _task('s1', null), // already confirmed by the server
    ], now);
    expect([for (final r in d.overdue) r.id], ['p-late', 's1']);
    expect([for (final r in d.dueToday) r.id], ['p-today', 'p-none']);
    expect(d.dueToday.first.pending, isTrue);
  });

  test('add / remove a vertex, free-hand outline', () {
    final sq = [const Offset(0, 0), const Offset(100, 0), const Offset(100, 100), const Offset(0, 100)];
    final added = insertVertex(sq, const Offset(50, 2), 5)!;
    expect(added, hasLength(5));
    expect(added[1], const Offset(50, 2), reason: 'inserted on the top edge, between its corners');
    expect(insertVertex(sq, const Offset(50, 50), 5), isNull, reason: 'far from every edge');
    expect(removeVertex(added, const Offset(51, 3), 5), sq);
    expect(removeVertex(sq.sublist(0, 3), const Offset(0, 0), 5), isNull, reason: 'a polygon keeps 3 corners');

    // a wobbly square drawn by finger becomes ~4 corners
    final stroke = <Offset>[
      for (var x = 0.0; x <= 100; x += 2) Offset(x, (x % 4) * 0.2),
      for (var y = 0.0; y <= 100; y += 2) Offset(100, y),
      for (var x = 100.0; x >= 0; x -= 2) Offset(x, 100),
      for (var y = 100.0; y >= 4; y -= 2) Offset(0, y),
    ];
    final poly = strokeToPolygon(stroke, 1, 3)!;
    expect(poly.length, inInclusiveRange(4, 5));
    expect(
      strokeToPolygon([const Offset(0, 0), const Offset(50, 0), const Offset(100, 0)], 1, 3),
      isNull,
      reason: 'a line',
    );
  });

  test('plant stats: yield fifths and last-activity buckets', () {
    final g = PackedGrid.fromJson({
      'plot_id': 'p',
      'layout': <String, dynamic>{},
      'ids': ['a', 'b', 'c', 'd', 'e', 'f'],
      'row': [1, 1, 1, 1, 1, 1],
      'pos': [1, 2, 3, 4, 5, 6],
      'kind': [0, 0, 0, 0, 0, 0],
      'status': [0, 0, 0, 0, 0, 0],
      'health': [-1, -1, -1, -1, -1, -1],
      'variety': [-1, -1, -1, -1, -1, -1],
    });
    expect(g.yieldBucket(0), -1, reason: 'no stats loaded yet');
    g.applyStats({
      'ids': ['a', 'b', 'c', 'd', 'e', 'zz'],
      'yield_kg': [10, 20, 30, 40, 50, 99],
      'days_since_done': [0, 20, 60, 120, null, 1],
    });
    expect([for (var i = 0; i < 6; i++) g.yieldBucket(i)], [0, 1, 2, 3, 4, -1]);
    expect([for (var i = 0; i < 6; i++) g.recentBucket(i)], [4, 3, 2, 1, -1, -1]);
  });

  test('schedule rule labels and weather incident text', () async {
    final l = await AppLocalizations.delegate.load(const Locale('en'));
    const ml = DefaultMaterialLocalizations();
    expect(ruleLabel(l, ml, {'freq': 'daily'}), 'Every day');
    expect(ruleLabel(l, ml, {'freq': 'every_n_days', 'interval': 3}), 'Every 3 days');
    expect(
      ruleLabel(l, ml, {
        'freq': 'weekly',
        'interval': 2,
        'weekdays': [1, 4],
      }),
      'Every 2 weeks · M T',
    );
    expect(
      weatherSummary(l, {
        'reasons': ['heavy_rain', 'gale'],
        'rain_mm': 120,
        'wind': 17.5,
      }),
      'Heavy rain 120 mm · Strong wind 17.5 m/s',
    );
  });

  testWidgets('task page saves the edited fields with the row version', (t) async {
    final repo = _Repo();
    await t.pumpWidget(_app(repo, const TaskPage(taskId: 'a1')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('task-title')), 'Weed P1 and P2');
    await t.tap(find.byKey(const Key('task-status')));
    await t.pumpAndSettle();
    await t.tap(find.text('In progress').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('task-save')));
    await t.pumpAndSettle();
    expect(repo.patches, hasLength(1));
    expect(repo.patches.single, containsPair('title', 'Weed P1 and P2'));
    expect(repo.patches.single, containsPair('status', 'in_progress'));
    expect(repo.patches.single['_version'], 4);
    expect(find.text('Saved'), findsOneWidget);
  });

  testWidgets('log stage goes through the offline record path with the batch id', (t) async {
    final repo = _Repo();
    await t.pumpWidget(
      _app(
        repo,
        Consumer(
          builder: (c, ref, _) => Scaffold(
            body: TextButton(onPressed: () => showStageLogDialog(c, ref, 'b1'), child: const Text('go')),
          ),
        ),
      ),
    );
    await t.tap(find.text('go'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('stage-stage')));
    await t.pumpAndSettle();
    await t.tap(find.text('Flowering').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('stage-save')));
    await t.pumpAndSettle();
    expect(repo.records.single.$1, 'stage_logs');
    expect(repo.records.single.$2, containsPair('batch_id', 'b1'));
    expect(repo.records.single.$2, containsPair('stage', 'g1'));
    expect(find.textContaining('Saved on this phone'), findsOneWidget);
  });
}

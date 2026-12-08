import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/livestock/presentation/feed.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/record_form.dart' show FieldOptions, ymd;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

// M12-B4: the group's Feed tab (feed cost with missing-data reasons, give feed, daily ration per head, move to a
// pasture, take off, grazing / ration lists) and the Pastures tab (who is on them, rest days).

final _today = ymd(DateTime.now());
final _feedScroll = find.descendant(of: find.byKey(const Key('group-feed-list')), matching: find.byType(Scrollable)).first;

final _herd = {
  'id': 'g1',
  'name': 'Milking',
  'kind': 'herd',
  'farm_id': 'f1',
  'species_id': 's1',
  'version': 1,
  'animal_count': 3,
};

Map<String, dynamic> _metric(String key, num? value, {List<Map<String, dynamic>> missing = const [], num comp = 1}) => {
  'key': key,
  'value': value,
  'completeness': value == null ? 0 : comp,
  'missing': missing,
};

class _FakeRepo extends WorkRepository {
  _FakeRepo({this.feedMetrics, this.pastureItems = const []}) : super(Dio(), Outbox(Dio()));
  final List<Map<String, dynamic>>? feedMetrics;
  final List<Map<String, dynamic>> pastureItems;
  final recorded = <(String, Map<String, dynamic>)>[];
  final patches = <(String, String, Map<String, dynamic>)>[];
  final deleted = <(String, String)>[];

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async => const PageData([]);

  @override
  Future<WorkRow> get(String table, String id) async => WorkRow(_herd);

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'grazing_moves')
      WorkRow({
        'id': 'gm1',
        'group_id': 'g1',
        'place_name': 'North pasture',
        'in_on': _today,
        'head_count': 3,
        'version': 1,
      }),
    if (table == 'grazing_moves')
      WorkRow({
        'id': 'gm0',
        'group_id': 'g1',
        'place_name': 'Napier plot',
        'in_on': '2026-11-01',
        'out_on': '2026-11-20',
        'head_count': 3,
        'version': 2,
      }),
    if (table == 'schedules')
      WorkRow({
        'id': 'r1',
        'title': 'Daily feed',
        'animal_group_id': 'g1',
        'active': true,
        'ration': [
          {'item_id': 'i1', 'qty': 2, 'per_head': true},
        ],
        'version': 1,
      }),
    if (table == 'activities')
      WorkRow({
        'id': 'a1',
        'title': 'Give feed',
        'status': 'done',
        'done_at': '${_today}T06:30:00Z',
        'animal_group_id': 'g1',
        'version': 2,
      }),
  ];

  @override
  Future<Map<String, dynamic>> groupFeed(String groupId) async => {
    'metrics':
        feedMetrics ??
        [
          _metric('feed_cost', 800),
          _metric('milk_l', 30),
          _metric('feed_cost_per_litre', 26.667),
        ],
  };

  @override
  Future<Map<String, dynamic>> pastures() async => {'items': pastureItems};

  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    recorded.add((table, body));
    return WorkRow({'id': 'x', 'version': 1, ...body});
  }

  @override
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
    patches.add((table, row.id, changes));
    return WorkRow({...row.json, ...changes});
  }

  @override
  Future<bool> delete(String table, String id) async {
    deleted.add((table, id));
    return true;
  }
}

class _FakeApi extends EntityApi {
  _FakeApi() : super(Dio());
  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      path.startsWith('/v1/fields')
      ? [('fl1', 'Napier plot')]
      : [('i1', 'Cattle feed (kg)'), ('i2', 'Green fodder (kg)')];
  @override
  Future<FieldOptions> lookups(String list, String lang) async => [];
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Future<_FakeRepo> _pump(
  WidgetTester t,
  Widget page, {
  _FakeRepo? fake,
  OrgAccess access = const OrgAccess(isOwner: true),
  Locale locale = const Locale('en'),
}) async {
  final repo = fake ?? _FakeRepo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(repo),
        entityApiProvider.overrideWithValue(_FakeApi()),
        orgAccessProvider.overrideWith(() => _Access(access)),
      ],
      child: MaterialApp(
        locale: locale,
        localizationsDelegates: const [
          AppLocalizations.delegate,
          GlobalMaterialLocalizations.delegate,
          GlobalWidgetsLocalizations.delegate,
          GlobalCupertinoLocalizations.delegate,
        ],
        supportedLocales: AppLocalizations.supportedLocales,
        home: page,
      ),
    ),
  );
  await t.pumpAndSettle();
  return repo;
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b4').path));

  Future<void> pick(WidgetTester t, String key, String option) async {
    await t.ensureVisible(find.byKey(Key(key)));
    await t.tap(find.byKey(Key(key)));
    await t.pumpAndSettle();
    await t.tap(find.text(option).last);
    await t.pumpAndSettle();
  }

  Future<void> save(WidgetTester t, String prefix) async {
    await t.ensureVisible(find.byKey(Key('$prefix-save')));
    await t.tap(find.byKey(Key('$prefix-save')));
    await t.pumpAndSettle();
  }

  Future<void> openFeedTab(WidgetTester t) async {
    await t.ensureVisible(find.byKey(const Key('group-tab-feed')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('group-tab-feed')));
    await t.pumpAndSettle();
  }

  testWidgets('Feed tab: cost per litre, grazing, ration and feed lists', (t) async {
    await _pump(t, const GroupPage(groupId: 'g1'));
    await openFeedTab(t);
    expect(t.widget<Text>(find.byKey(const Key('metric-feed_cost_per_litre'))).data, '26.67');
    expect(t.widget<Text>(find.byKey(const Key('metric-milk_l'))).data, '30 l');
    expect(find.text('North pasture'), findsOneWidget);
    expect(find.textContaining('Since $_today'), findsOneWidget);
    expect(find.byKey(const Key('graze-out-gm1')), findsOneWidget);
    expect(find.byKey(const Key('graze-out-gm0')), findsNothing, reason: 'already off that pasture');
    await t.scrollUntilVisible(find.byKey(const Key('ration-r1')), 200, scrollable: _feedScroll);
    expect(find.textContaining('2 per animal'), findsOneWidget);
    await t.scrollUntilVisible(find.byKey(const Key('fed-a1')), 200, scrollable: _feedScroll);
    expect(find.byKey(const Key('fed-a1')), findsOneWidget);
  });

  testWidgets('feed cost without milk or with an unpriced fodder says why', (t) async {
    await _pump(
      t,
      const GroupPage(groupId: 'g1'),
      fake: _FakeRepo(
        feedMetrics: [
          _metric('feed_cost', 600, comp: 0.5),
          _metric(
            'milk_l',
            null,
            missing: [
              {'code': 'no_milk', 'label': 'No milk recorded for this group in this period'},
            ],
          ),
          _metric(
            'feed_cost_per_litre',
            null,
            missing: [
              {'code': 'feed_cost_missing', 'label': '1 of 2 feed lines have no cost'},
              {'code': 'no_milk', 'label': 'No milk recorded for this group in this period'},
            ],
          ),
        ],
      ),
    );
    await openFeedTab(t);
    expect(t.widget<Text>(find.byKey(const Key('metric-feed_cost_per_litre'))).data, '—');
    expect(find.text('No milk recorded for this group in this period'), findsOneWidget);
    expect(find.text('1 of 2 feed lines have no cost'), findsOneWidget);
  });

  testWidgets('give feed: a done task on the group with its lines', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await openFeedTab(t);
    await t.tap(find.byKey(const Key('group-feed')));
    await t.pumpAndSettle();
    await pick(t, 'feed-form-item_1', 'Cattle feed (kg)');
    await t.enterText(find.byKey(const Key('feed-form-qty_1')), '20');
    await pick(t, 'feed-form-item_2', 'Green fodder (kg)');
    await t.enterText(find.byKey(const Key('feed-form-qty_2')), '100');
    await save(t, 'feed-form');
    final (table, body) = repo.recorded.single;
    expect(table, 'activities');
    expect(body['animal_group_id'], 'g1');
    expect(body['status'], 'done');
    expect(body['inputs'], [
      {'item_id': 'i1', 'qty': 20},
      {'item_id': 'i2', 'qty': 100},
    ]);
    expect(body.containsKey('type'), isFalse, reason: 'the server makes it a feeding task');
  });

  testWidgets('daily ration per head becomes a schedule with ration lines', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await openFeedTab(t);
    await t.tap(find.byKey(const Key('group-ration')));
    await t.pumpAndSettle();
    await pick(t, 'ration-form-item_1', 'Cattle feed (kg)');
    await t.enterText(find.byKey(const Key('ration-form-qty_1')), '2');
    await save(t, 'ration-form');
    final (table, body) = repo.recorded.single;
    expect(table, 'schedules');
    expect(body['animal_group_id'], 'g1');
    expect(body['rrule'], {'freq': 'daily'});
    expect(body['next_run'], _today);
    expect(body['ration'], [
      {'item_id': 'i1', 'qty': 2, 'per_head': true},
    ]);
  });

  testWidgets('move to a pasture or field; take off today; edit and delete a stay', (t) async {
    final repo = await _pump(
      t,
      const GroupPage(groupId: 'g1'),
      fake: _FakeRepo(
        pastureItems: [
          {'kind': 'feature', 'id': 'p1', 'name': 'North pasture', 'farm_id': 'f1', 'on_now': <dynamic>[]},
          {'kind': 'feature', 'id': 'p9', 'name': 'Other farm pasture', 'farm_id': 'f2', 'on_now': <dynamic>[]},
        ],
      ),
    );
    await openFeedTab(t);
    await t.tap(find.byKey(const Key('group-graze')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('graze-form-place')));
    await t.pumpAndSettle();
    expect(find.text('Other farm pasture'), findsNothing, reason: 'only the group farm');
    await t.tap(find.text('Napier plot').last);
    await t.pumpAndSettle();
    await save(t, 'graze-form');
    var (table, body) = repo.recorded.single;
    expect(table, 'grazing_moves');
    expect(body, {'group_id': 'g1', 'field_id': 'fl1', 'in_on': _today});

    await t.tap(find.byKey(const Key('group-graze')));
    await t.pumpAndSettle();
    await pick(t, 'graze-form-place', 'North pasture');
    await save(t, 'graze-form');
    (table, body) = repo.recorded.last;
    expect(body['feature_id'], 'p1');

    await t.tap(find.byKey(const Key('graze-out-gm1')));
    await t.pumpAndSettle();
    expect(repo.patches.single.$1, 'grazing_moves');
    expect(repo.patches.single.$3, {'out_on': _today});

    await t.tap(find.byKey(const Key('graze-gm0')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('graze-edit-head_count')), '2');
    await save(t, 'graze-edit');
    expect(repo.patches.last.$3, {'head_count': 2});
    await t.tap(find.byKey(const Key('graze-gm0')));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('graze-edit-delete')));
    await t.tap(find.byKey(const Key('graze-edit-delete')));
    await t.pumpAndSettle();
    if (find.text('Delete').evaluate().isNotEmpty) {
      await t.tap(find.text('Delete').last);
      await t.pumpAndSettle();
    }
    expect(repo.deleted, [('grazing_moves', 'gm0')]);
  });

  testWidgets('pause a ration', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await openFeedTab(t);
    await t.scrollUntilVisible(find.byKey(const Key('ration-r1')), 200, scrollable: _feedScroll);
    await t.drag(_feedScroll, const Offset(0, -150));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('ration-r1')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('ration-edit-active')));
    await t.pumpAndSettle();
    await save(t, 'ration-edit');
    expect(repo.patches.single.$2, 'r1');
    expect(repo.patches.single.$3, {'active': false});
  });

  testWidgets('no feed buttons without create rights', (t) async {
    await _pump(
      t,
      const GroupPage(groupId: 'g1'),
      access: const OrgAccess(codes: {'livestock.view', 'activities.view'}),
    );
    await openFeedTab(t);
    expect(find.byKey(const Key('group-feed')), findsNothing);
    expect(find.byKey(const Key('group-graze')), findsNothing);
    expect(find.byKey(const Key('graze-out-gm1')), findsNothing);
  });

  testWidgets('pastures: grazed now, resting days (Hindi too)', (t) async {
    final items = [
      {
        'kind': 'feature',
        'id': 'p1',
        'name': 'North pasture',
        'farm_name': 'Home',
        'on_now': [
          {'group_id': 'g1', 'group_name': 'Milking'},
        ],
      },
      {'kind': 'field', 'id': 'fl1', 'name': 'Napier plot', 'farm_name': 'Home', 'on_now': <dynamic>[], 'rest_days': 3},
      {'kind': 'feature', 'id': 'p2', 'name': 'South', 'farm_name': 'Home', 'on_now': <dynamic>[]},
    ];
    await _pump(t, const Scaffold(body: PastureList()), fake: _FakeRepo(pastureItems: items));
    expect(find.textContaining('Grazed now by Milking'), findsOneWidget);
    expect(find.textContaining('Resting 3 days'), findsOneWidget);
    expect(find.textContaining('Not grazed yet'), findsOneWidget);
    await _pump(t, const Scaffold(body: PastureList()), fake: _FakeRepo(pastureItems: items), locale: const Locale('hi'));
    expect(find.textContaining('3 दिन से आराम'), findsOneWidget);
  });

  testWidgets('pastures: empty state', (t) async {
    await _pump(t, const Scaffold(body: PastureList()));
    expect(find.text('No pastures yet'), findsOneWidget);
  });
}

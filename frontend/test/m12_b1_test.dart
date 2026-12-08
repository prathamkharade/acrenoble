import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/livestock/presentation/livestock_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

final _cow = {
  'id': 'c1',
  'tag': 'IN-1001',
  'name': 'Gauri',
  'sex': 'f',
  'status': 'active',
  'version': 2,
  'farm_id': 'f1',
  'group_id': 'g1',
  'species_id': 's1',
  'born_on': '2021-03-01',
  'last_weight_kg': 412.5,
};
final _herd = {'id': 'g1', 'name': 'Milking', 'kind': 'herd', 'farm_id': 'f1', 'species_id': 's1', 'version': 1};

class _FakeRepo extends WorkRepository {
  _FakeRepo() : super(Dio(), Outbox(Dio()));
  final lists = <(String, ListQuery)>[];
  final recorded = <(String, Map<String, dynamic>)>[];

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    lists.add((table, q));
    return PageData([
      if (table == 'animals') WorkRow(_cow),
      if (table == 'animal_groups') WorkRow({..._herd, 'head_count': null}),
    ]);
  }

  @override
  Future<WorkRow> get(String table, String id) async => WorkRow(table == 'animals' ? _cow : _herd);

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'animal_events')
      WorkRow({
        'id': 'e1',
        'kind': 'weight',
        'date': '2026-12-01',
        'measures': {'weight_kg': 412.5},
        'version': 1,
      }),
    if (table == 'animals') WorkRow(_cow),
  ];

  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    recorded.add((table, body));
    return WorkRow({'id': 'x${recorded.length}', 'version': 1, ...body});
  }
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Future<_FakeRepo> _pump(WidgetTester t, Widget page, {Locale locale = const Locale('en')}) async {
  final repo = _FakeRepo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(repo),
        orgAccessProvider.overrideWith(() => _Access(const OrgAccess(isOwner: true))),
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
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b1').path));

  test('livestock is off until switched on — for owners too — and its tab sits before Settings', () async {
    Future<List<int>> tabs(OrgAccess a) async {
      final c = ProviderContainer(overrides: [orgAccessProvider.overrideWith(() => _Access(a))]);
      addTearDown(c.dispose);
      await c.read(orgAccessProvider.future);
      return c.read(visibleTabsProvider);
    }

    const off = OrgAccess(isOwner: true, modulesOff: {'livestock'});
    expect(off.can('livestock.view'), isFalse);
    expect(off.can('activities.view'), isTrue);
    expect(await tabs(off), [0, 1, 2, 3, 4]);
    expect(await tabs(const OrgAccess(isOwner: true, codes: {})), [0, 1, 2, 3, 5, 4]);
    expect(await tabs(const OrgAccess(codes: {'livestock.view'})), [0, 5, 4]);
    final fromJson = OrgAccess.fromJson({
      'is_owner': true,
      'permissions': <String>[],
      'modules_off': ['livestock'],
    });
    expect(fromJson.can('livestock.create'), isFalse);
  });

  test('unknown access (loading, offline with no copy) does not show an optional tab', () async {
    final c = ProviderContainer(overrides: [orgAccessProvider.overrideWith(() => _Access(const OrgAccess()))]);
    addTearDown(c.dispose);
    expect(c.read(visibleTabsProvider), [0, 1, 2, 3, 4]);
  });

  testWidgets('Animals tab lists animals on the farm and switches to those that left', (t) async {
    final repo = await _pump(t, const LivestockPage());
    expect(find.text('IN-1001 · Gauri'), findsOneWidget);
    expect(find.textContaining('Last weight 412.5 kg'), findsOneWidget);
    expect(repo.lists.last.$2.filters['status][in'], 'active,dry,pregnant,missing');
    await t.tap(find.byKey(const Key('animals-left')));
    await t.pumpAndSettle();
    expect(repo.lists.last.$2.filters['status][in'], 'sold,dead,culled');
    await t.tap(find.byKey(const Key('tab-groups')));
    await t.pumpAndSettle();
    expect(find.text('Milking'), findsOneWidget);
    expect(find.byKey(const Key('livestock-add-group')), findsOneWidget);
  });

  testWidgets('animal page shows details, actions and the history', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'));
    expect(find.text('IN-1001'), findsOneWidget);
    expect(find.text('Gauri'), findsOneWidget);
    expect(find.byKey(const Key('animal-move')), findsOneWidget);
    expect(find.byKey(const Key('animal-exit')), findsOneWidget);
    expect(find.text('Weight'), findsOneWidget);
    expect(find.textContaining('412.5 kg'), findsWidgets);
  });

  testWidgets('add several: numbered tags, one write each (offline-safe)', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    expect(find.text('1 animals'), findsOneWidget);
    await t.tap(find.byKey(const Key('group-add-several')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('bulk-prefix')), 'M-');
    await t.enterText(find.byKey(const Key('bulk-first')), '7');
    await t.enterText(find.byKey(const Key('bulk-count')), '3');
    await t.pumpAndSettle();
    expect(find.text('Tags M-007 to M-009'), findsOneWidget);
    await t.tap(find.byKey(const Key('bulk-save')));
    await t.pumpAndSettle();
    expect([for (final r in repo.recorded) r.$2['tag']], ['M-007', 'M-008', 'M-009']);
    expect(
      repo.recorded.every((r) => r.$1 == 'animals' && r.$2['group_id'] == 'g1' && r.$2['species_id'] == 's1'),
      isTrue,
    );
    expect(find.text('3 animals added'), findsOneWidget);
  });

  testWidgets('Hindi: animal page renders without overflow', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'), locale: const Locale('hi'));
    expect(find.text('इतिहास'), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}

// M10c-B2: people & access UI — members/roles screens, tabs hidden by .view, amounts hidden
// without see_money, area unit conversion, worker edit form sends only changes, Pay wages.
import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/format/area_units.dart';
import 'package:app/core/format/org_format.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/money/data/money_repository.dart';
import 'package:app/features/money/presentation/money_widgets.dart';
import 'package:app/features/money/presentation/worker_page.dart';
import 'package:app/features/team/data/team_repository.dart';
import 'package:app/features/team/presentation/role_page.dart';
import 'package:app/features/team/presentation/team_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class FakeTeam extends TeamRepository {
  FakeTeam() : super(Dio());
  final saved = <Map<String, dynamic>>[];
  final updates = <Map<String, dynamic>>[];
  static final roleList = [
    Role({
      'id': 'r0',
      'name': 'Owner',
      'is_owner': true,
      'permissions': <String>[],
      'see_money': true,
      'members': 1,
      'version': 1,
    }),
    Role({
      'id': 'r1',
      'name': 'Supervisor',
      'permissions': ['activities.view', 'activities.edit'],
      'members': 2,
      'version': 3,
    }),
  ];
  @override
  Future<PageData<Member>> members(ListQuery q, String? cursor) async => PageData([
    Member({
      'id': 'u1',
      'name': 'Asha Owner',
      'username': 'farm1.asha',
      'role_id': 'r0',
      'role_name': 'Owner',
      'is_owner': true,
      'version': 1,
    }),
    Member({
      'id': 'u2',
      'name': 'Ravi',
      'username': 'farm1.ravi',
      'role_id': 'r1',
      'role_name': 'Supervisor',
      'title': 'Head',
      'active': false,
      'version': 4,
    }),
  ]);
  @override
  Future<List<Role>> roles() async => roleList;
  @override
  Future<List<PermModule>> permissions() async => const [
    PermModule('activities', 'work', ['view', 'create', 'edit', 'delete', 'approve', 'export'], false),
    PermModule('expenses', 'money', ['view', 'create'], true),
  ];
  @override
  Future<Map<String, dynamic>> org() async => {
    'code': 'farm1',
    'version': 2,
    'format': {'area_unit': 'acre'},
  };
  @override
  Future<(Member, String)> addMember(Map<String, dynamic> body) async {
    saved.add(body);
    return (Member({'id': 'u3', 'name': body['name'], 'username': 'farm1.${body['login']}'}), 'Temp-Pass-123');
  }

  @override
  Future<Member> updateMember(String id, Map<String, dynamic> body) async {
    updates.add({'id': id, ...body});
    return Member({'id': id});
  }

  @override
  Future<Role> saveRole(String? id, Map<String, dynamic> body) async {
    saved.add({'id': id, ...body});
    return Role({'id': id ?? 'new'});
  }
}

class FakeMoney extends MoneyRepository {
  FakeMoney() : super(Dio(), Outbox(Dio()));
  final calls = <String>[];
  num balance = 0;
  @override
  Future<PageData<MoneyRow>> list(
    String path,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async => PageData([
    MoneyRow({
      'id': 'e1',
      'kind': 'wage_earned',
      'status': 'posted',
      'amount': 1000,
      'effect': -1000,
      'date': '2026-11-30',
      'period_from': '2026-11-01',
      'period_to': '2026-11-30',
    }),
  ]);
  @override
  Future<MoneyRow> get(String path) async => MoneyRow({
    'id': 'w1',
    'name': 'Sita',
    'type': 'daily',
    'wage_type': 'daily',
    'wage_rate': 500,
    'balance': balance,
    'version': 2,
    'phone': '+91 98765 43210',
    'skills': <String>[],
  });
  @override
  Future<List<MoneyLookup>> lookups(String list, String lang) async => list == 'job'
      ? const [MoneyLookup('j1', 'Labourer')]
      : const [MoneyLookup('s1', 'Pruning'), MoneyLookup('s2', 'Spraying')];
  @override
  Future<MoneyRow> computeWages(String personId, String from, String to) async {
    calls.add('wages $from..$to');
    balance = -2500;
    return MoneyRow({'id': 'e2', 'kind': 'wage_earned', 'amount': 2500});
  }

  @override
  Future<MoneyRow> updateWorker(String id, Map<String, dynamic> body) async {
    calls.add('patch ${body.keys.toList()..sort()}');
    return MoneyRow({'id': id, ...body});
  }

  @override
  Future<MoneyRow?> ledgerEntry(Map<String, dynamic> body) async {
    calls.add('ledger ${body['kind']} ${body['amount']}');
    return MoneyRow({'id': 'e3', 'status': 'posted'});
  }
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

class _Format extends OrgFormatController {
  @override
  Future<OrgFormat> build() async => const OrgFormat();
}

Future<ProviderContainer> _pump(
  WidgetTester t,
  Widget page, {
  OrgAccess access = const OrgAccess(isOwner: true),
  FakeTeam? team,
  FakeMoney? money,
}) async {
  t.view.physicalSize = const Size(412, 915);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  final c = ProviderContainer(
    overrides: [
      orgAccessProvider.overrideWith(() => _Access(access)),
      orgFormatProvider.overrideWith(_Format.new),
      teamRepositoryProvider.overrideWithValue(team ?? FakeTeam()),
      moneyRepositoryProvider.overrideWithValue(money ?? FakeMoney()),
    ],
  );
  addTearDown(c.dispose);
  await t.pumpWidget(
    UncontrolledProviderScope(
      container: c,
      child: MaterialApp(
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
  return c;
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('team').path));

  test('tabs: hidden by .view codes; unknown access shows all', () async {
    ProviderContainer make(OrgAccess? a) =>
        ProviderContainer(overrides: [orgAccessProvider.overrideWith(() => _Access(a ?? const OrgAccess()))]);
    final worker = make(const OrgAccess(codes: {'activities.view', 'attendance.create'}));
    addTearDown(worker.dispose);
    await worker.read(orgAccessProvider.future);
    expect(worker.read(visibleTabsProvider), [0, 2, 3, 4], reason: 'no structure.view → no Farm tab');
    final viewer = make(const OrgAccess(codes: {'structure.view'}));
    addTearDown(viewer.dispose);
    await viewer.read(orgAccessProvider.future);
    expect(viewer.read(visibleTabsProvider), [0, 1, 4]);
    final unknown = make(null);
    addTearDown(unknown.dispose);
    await unknown.read(orgAccessProvider.future);
    expect(unknown.read(visibleTabsProvider), [0, 1, 2, 3, 4]);
  });

  test('area unit: typed value ↔ m²', () {
    const guntha = AreaUnit('guntha', {'en': 'Guntha', 'hi': 'गुंठा'}, 101.17141056);
    expect(guntha.toM2(40), closeTo(4046.86, 0.01), reason: '40 guntha = 1 acre');
    expect(AreaUnit.acre.fromM2(guntha.toM2(40)), closeTo(1, 1e-9));
    expect(guntha.label('hi'), 'गुंठा');
    expect(const AreaUnit('x', {}, 1).label('hi'), 'x');
    expect(const OrgFormat().area(10000, 10000, unitLabel: 'Hectare'), '1 Hectare');
  });

  testWidgets('members: list with role/title/disabled; add shows the one-time password', (t) async {
    final team = FakeTeam();
    await _pump(t, const TeamPage(), team: team);
    expect(find.text('Asha Owner'), findsOneWidget);
    expect(find.textContaining('Supervisor · Head · farm1.ravi · Disabled'), findsOneWidget);
    expect(find.byType(Tab), findsNWidgets(2));
    await t.tap(find.byKey(const Key('team-add-member')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('member-name')), 'Mohan');
    await t.enterText(find.byKey(const Key('member-login')), 'mo han!');
    await t.tap(find.byKey(const Key('member-role')));
    await t.pumpAndSettle();
    await t.tap(find.text('Supervisor').last);
    await t.pumpAndSettle();
    expect(t.widget<FilledButton>(find.byKey(const Key('member-save'))).onPressed, isNull, reason: '18+ not confirmed');
    await t.tap(find.byKey(const Key('member-age')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('member-save')));
    await t.pumpAndSettle();
    expect(team.saved.single, {'name': 'Mohan', 'login': 'mohan', 'role_id': 'r1', 'age_confirmed': true});
    expect(find.text('Temp-Pass-123'), findsOneWidget);
    expect(find.text('farm1.mohan'), findsOneWidget);
  });

  testWidgets('members: non-owner cannot hand out the owner role', (t) async {
    await _pump(t, const TeamPage(), access: const OrgAccess(codes: {'members.view', 'members.create', 'roles.view'}));
    await t.tap(find.byKey(const Key('team-add-member')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('member-role')));
    await t.pumpAndSettle();
    expect(find.text('Owner'), findsNothing);
  });

  testWidgets('member sheet: re-enable sends only the change with the version', (t) async {
    final team = FakeTeam();
    await _pump(t, const TeamPage(), team: team);
    await t.tap(find.byKey(const Key('member-Ravi')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('member-sheet-active')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('member-sheet-save')));
    await t.pumpAndSettle();
    expect(team.updates.single, {'id': 'u2', 'version': 4, 'active': true});
  });

  testWidgets('members: roles tab hidden without roles.view, no add without members.create', (t) async {
    await _pump(t, const TeamPage(), access: const OrgAccess(codes: {'members.view'}));
    expect(find.byType(Tab), findsNothing);
    expect(find.byKey(const Key('team-add-member')), findsNothing);
    expect(find.text('Ravi'), findsOneWidget);
  });

  testWidgets('role editor: an action ticks view; unticking view clears the module', (t) async {
    final team = FakeTeam();
    await _pump(t, const RolePage(roleId: 'r1'), team: team);
    expect(find.text('Supervisor'), findsWidgets);
    await t.tap(find.byKey(const Key('role-group-money')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('perm-expenses.create')));
    await t.pumpAndSettle();
    expect(t.widget<FilterChip>(find.byKey(const Key('perm-expenses.view'))).selected, isTrue);
    await t.tap(find.byKey(const Key('role-group-work')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('perm-activities.view')));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('role-save')));
    await t.tap(find.byKey(const Key('role-save')));
    await t.pumpAndSettle();
    expect(team.saved.single['permissions'], ['expenses.create', 'expenses.view']);
    expect(team.saved.single['version'], 3);
  });

  testWidgets('role editor: owner role is read-only', (t) async {
    await _pump(t, const RolePage(roleId: 'r0'));
    expect(find.byKey(const Key('role-save')), findsNothing);
    expect(find.byKey(const Key('role-delete')), findsNothing);
  });

  testWidgets('worker: edit sends only changed fields; skills picker', (t) async {
    final money = FakeMoney();
    await _pump(t, const WorkerPage(personId: 'w1'), money: money);
    await t.tap(find.byKey(const Key('worker-edit')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('worker-skill-Pruning')));
    await t.enterText(find.byKey(const Key('worker-wage')), '550');
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('worker-save')));
    await t.tap(find.byKey(const Key('worker-save')));
    await t.pumpAndSettle();
    expect(money.calls, ['patch [skills, version, wage_rate]']);
  });

  testWidgets('worker: no wage fields, no balance and no Pay wages without see_money', (t) async {
    await _pump(
      t,
      const WorkerPage(personId: 'w1'),
      access: const OrgAccess(
        codes: {'people.view', 'people.edit', 'worker_money.view', 'worker_money.create'},
        seeMoney: false,
      ),
    );
    expect(find.byKey(const Key('ledger-pay-wages')), findsNothing);
    expect(find.descendant(of: find.byType(BalanceChip), matching: find.byType(Text)), findsNothing);
    await t.tap(find.byKey(const Key('worker-edit')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('worker-wage')), findsNothing);
  });

  testWidgets('Pay wages: adds wages from the day after the last period, then pays what is owed', (t) async {
    final money = FakeMoney();
    await _pump(t, const WorkerPage(personId: 'w1'), money: money);
    await t.tap(find.byKey(const Key('ledger-pay-wages')));
    await t.pumpAndSettle();
    expect(find.text('2026-12-01'), findsOneWidget, reason: 'day after the last period_to');
    await t.tap(find.byKey(const Key('wages-next')));
    await t.pumpAndSettle();
    expect(money.calls.first, startsWith('wages 2026-12-01..'));
    expect(find.widgetWithText(TextField, '2500'), findsOneWidget, reason: 'owed amount prefilled');
    await t.tap(find.byKey(const Key('money-save')));
    await t.pumpAndSettle();
    expect(money.calls.last, 'ledger wage_paid 2500.0');
  });

  testWidgets('Pay wages: cancel stops; unticked skips the calculation', (t) async {
    final money = FakeMoney();
    await _pump(t, const WorkerPage(personId: 'w1'), money: money);
    await t.tap(find.byKey(const Key('ledger-pay-wages')));
    await t.pumpAndSettle();
    await t.tap(find.text('Cancel'));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('money-amount')), findsNothing);
    await t.tap(find.byKey(const Key('ledger-pay-wages')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('wages-calc')));
    await t.tap(find.byKey(const Key('wages-next')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('money-amount')), findsOneWidget);
    expect(money.calls, isEmpty);
  });
}

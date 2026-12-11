import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/insights/data/insights_repository.dart';
import 'package:app/features/insights/presentation/insights_page.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/livestock_numbers.dart';
import 'package:app/features/settings/alert_settings_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/record_form.dart' show FieldOptions;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/misc.dart' show Override;
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

// M12-B5: herd and animal numbers with their missing-data reasons, putting a collar on a cow, livestock alert
// thresholds (only while the module is on), livestock alerts opening the animal or group.

Map<String, dynamic> _metric(
  String key,
  num? value, {
  String unit = '',
  List<Map<String, dynamic>> missing = const [],
}) => {'key': key, 'value': value, 'unit': unit, 'completeness': value == null ? 0 : 1, 'missing': missing};

Map<String, dynamic> _why(String code, String label) => {'code': code, 'label': label};

final _cow = {
  'id': 'a1',
  'tag': 'MH-104',
  'name': 'Laxmi',
  'sex': 'f',
  'status': 'active',
  'group_id': 'g1',
  'species_id': 's1',
  'version': 3,
};

class _Repo extends WorkRepository {
  _Repo({this.animal}) : super(Dio(), Outbox(Dio()));
  final Map<String, dynamic>? animal;

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async => const PageData([]);

  @override
  Future<WorkRow> get(String table, String id) async => WorkRow(animal ?? _cow);

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [];

  @override
  Future<Map<String, dynamic>> animalNumbers(String animalId) async => {
    'metrics': [
      _metric('milk_per_day', 11.2, unit: 'l'),
      _metric('lactation_yield', 336, unit: 'l'),
      _metric('days_in_milk', 30, unit: 'days'),
      _metric('calving_interval', null, unit: 'days', missing: [_why('one_birth', 'Needs two births or more')]),
      _metric('conception_rate', null, unit: '%', missing: [_why('no_services', 'No services (AI or bull) recorded')]),
    ],
  };

  @override
  Future<Map<String, dynamic>> groupFeed(String groupId) async => {
    'metrics': [
      _metric('feed_cost', 12250),
      _metric('eggs_per_hen_day', 87.5, unit: '%'),
      _metric('mortality_pct', 1.3, unit: '%'),
      _metric('weight_gain', 27, unit: 'kg'),
      _metric('fcr', 2.04, unit: 'kg/kg'),
      _metric('feed_cost_per_kg_gain', null, unit: 'money/kg', missing: [_why('no_weights', 'Weigh a sample')]),
      _metric('milk_per_animal_day', null, unit: 'l', missing: [_why('no_milk', 'No milk recorded')]),
    ],
  };
}

class _Api extends EntityApi {
  _Api({this.devices = const []}) : super(Dio());
  final List<Map<String, dynamic>> devices;
  final patches = <(String, int, Map<String, dynamic>)>[];

  @override
  Future<Map<String, dynamic>> get(String path, [Map<String, dynamic>? q]) async => {'items': devices};

  @override
  Future<Map<String, dynamic>> patch(String path, int version, Map<String, dynamic> body) async {
    patches.add((path, version, body));
    return {};
  }

  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      [];
  @override
  Future<FieldOptions> lookups(String list, String lang) async => [];
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Widget _app(
  Widget home, {
  _Repo? repo,
  _Api? api,
  OrgAccess access = const OrgAccess(isOwner: true),
  Locale locale = const Locale('en'),
  List<Override> more = const [],
}) => ProviderScope(
  overrides: [
    workRepositoryProvider.overrideWithValue(repo ?? _Repo()),
    entityApiProvider.overrideWithValue(api ?? _Api()),
    orgAccessProvider.overrideWith(() => _Access(access)),
    ...more,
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
    home: home,
  ),
);

class _Settings extends AlertSettingsNotifier {
  Map<String, dynamic>? saved;
  @override
  Future<AlertSettings> build() async => const AlertSettings(
    thresholds: {
      'yield_drop_pct': 25,
      'milk_drop_pct': 25,
      'no_heat_days': 60,
      'birth_due_days': 7,
      'dose_due_days': 3,
      'flock_mortality_pct': 1,
      'thi_max': 72,
      'activity_spike_pct': 80,
      'activity_drop_pct': 40,
    },
    costs: null,
    defaults: {},
  );

  @override
  Future<void> save(Map<String, dynamic> body) async => saved = body;
}

class _Alerts extends InsightsRepository {
  _Alerts() : super(Dio());
  @override
  Future<List<Map<String, dynamic>>> summary() async => [];
  @override
  Future<List<Map<String, dynamic>>> alerts() async => [
    {
      'id': 'x1',
      'rule': 'milk_drop',
      'severity': 'medium',
      'status': 'open',
      'version': 1,
      'title': 'MH-104: milk 42% below her 7-day average',
      'entity': 'animals',
      'entity_id': 'a1',
    },
    {
      'id': 'x2',
      'rule': 'flock_mortality',
      'severity': 'high',
      'status': 'open',
      'version': 1,
      'title': 'Layers: 6 died on 8 Dec (2%)',
      'entity': 'animal_groups',
      'entity_id': 'g9',
    },
    {
      'id': 'x3',
      'rule': 'stock_low',
      'severity': 'medium',
      'status': 'open',
      'version': 1,
      'title': 'Urea: below minimum stock',
      'entity': 'items',
      'entity_id': 'i1',
    },
  ];
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b5').path));

  testWidgets('animal page: her numbers, each empty one says why', (t) async {
    await t.pumpWidget(_app(const AnimalPage(animalId: 'a1')));
    await t.pumpAndSettle();
    final card = find.byKey(const Key('animal-numbers'));
    await t.ensureVisible(card);
    expect(find.descendant(of: card, matching: find.text('11.2 l')), findsOneWidget);
    expect(find.byKey(const Key('number-lactation_yield')), findsOneWidget);
    expect(find.text('336 l'), findsOneWidget);
    expect(find.text('30 days'), findsOneWidget);
    expect(find.text('Needs two births or more'), findsOneWidget);
    expect(find.text('No services (AI or bull) recorded'), findsOneWidget);
  });

  testWidgets('a bull has no milk numbers', (t) async {
    await t.pumpWidget(
      _app(
        const AnimalPage(animalId: 'a1'),
        repo: _Repo(animal: {..._cow, 'sex': 'm'}),
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('animal-numbers')), findsNothing);
  });

  testWidgets('put a collar on the cow; only livestock sensors are offered', (t) async {
    final api = _Api(
      devices: [
        {
          'id': 'd1',
          'name': 'Collar 7',
          'version': 4,
          'model': {'code': 'livestock_collar'},
        },
        {
          'id': 'd2',
          'name': 'Soil probe',
          'version': 1,
          'model': {'code': 'soil_moisture_2d'},
        },
      ],
    );
    await t.pumpWidget(_app(const AnimalPage(animalId: 'a1'), api: api));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('animal-sensor')));
    await t.tap(find.byKey(const Key('animal-sensor')));
    await t.pumpAndSettle();
    expect(find.text('Soil probe'), findsNothing);
    await t.tap(find.byKey(const Key('attach-d1')));
    await t.pumpAndSettle();
    final (path, version, body) = api.patches.single;
    expect((path, version), ('/v1/devices/d1', 4));
    expect(body, {'target_type': 'animal', 'target_id': 'a1'});
    expect(find.text('Collar 7 is now on this animal'), findsOneWidget);
  });

  testWidgets('no livestock sensor yet: says where to add one; no button without sensors.edit', (t) async {
    await t.pumpWidget(_app(const AnimalPage(animalId: 'a1')));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('animal-sensor')));
    await t.tap(find.byKey(const Key('animal-sensor')));
    await t.pumpAndSettle();
    expect(find.textContaining('No collar or milk meter yet'), findsOneWidget);

    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(
      _app(
        const AnimalPage(animalId: 'a1'),
        access: const OrgAccess(codes: {'livestock.view', 'livestock.create'}),
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('animal-sensor')), findsNothing);
    expect(find.byKey(const Key('animal-health')), findsOneWidget);
  });

  testWidgets('flock numbers: laying %, deaths, FCR (Hindi too)', (t) async {
    await t.pumpWidget(
      _app(
        const Scaffold(
          body: SingleChildScrollView(child: HerdNumbersCard(groupId: 'g1', flock: true)),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('87.5 %'), findsOneWidget);
    expect(find.text('1.30 %'), findsOneWidget);
    expect(find.text('2.04'), findsOneWidget, reason: 'kg/kg is shown bare');
    expect(find.text('Weigh a sample'), findsOneWidget);
    expect(find.text('No milk recorded'), findsNothing, reason: 'milk is not a flock number');

    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(
      _app(
        const Scaffold(
          body: SingleChildScrollView(child: HerdNumbersCard(groupId: 'g1', flock: true)),
        ),
        locale: const Locale('hi'),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('झुंड के आंकड़े (पिछले 30 दिन)'), findsOneWidget);
    expect(find.text('अंडा उत्पादन (प्रति मुर्गी-दिन)'), findsOneWidget);
  });

  testWidgets('herd numbers show milk per animal-day and say why it is empty', (t) async {
    await t.pumpWidget(
      _app(
        const Scaffold(
          body: SingleChildScrollView(child: HerdNumbersCard(groupId: 'g1')),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('Milk per animal per day'), findsOneWidget);
    expect(find.text('No milk recorded'), findsOneWidget);
    expect(find.text('Laying (eggs per hen-day)'), findsNothing);
  });

  testWidgets('livestock thresholds only while the module is on; all keys are saved', (t) async {
    final s = _Settings();
    await t.pumpWidget(_app(const AlertSettingsPage(), more: [alertSettingsProvider.overrideWith(() => s)]));
    await t.pumpAndSettle();
    await t.scrollUntilVisible(
      find.byKey(const Key('setting-thi_max')),
      200,
      scrollable: find.byType(Scrollable).first,
    );
    expect(find.text('Barn heat stress: THI above'), findsOneWidget);
    expect(find.text('Livestock'), findsOneWidget);

    final off = _Settings();
    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(
      _app(
        const AlertSettingsPage(),
        access: const OrgAccess(isOwner: true, modulesOff: {'livestock'}),
        more: [alertSettingsProvider.overrideWith(() => off)],
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('setting-thi_max')), findsNothing);
    expect(find.byKey(const Key('setting-yield_drop_pct')), findsOneWidget);
    await t.scrollUntilVisible(find.byKey(const Key('settings-save')), 300, scrollable: find.byType(Scrollable).first);
    await t.ensureVisible(find.byKey(const Key('settings-save')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('settings-save')));
    await t.pumpAndSettle();
    final th = off.saved!['thresholds'] as Map;
    expect(th['thi_max'], 72, reason: 'hidden livestock thresholds are kept');
    expect(th['no_heat_days'], 60);
  });

  testWidgets('a livestock alert opens its animal or group; others stay put', (t) async {
    final router = GoRouter(
      routes: [
        GoRoute(path: '/', builder: (_, _) => const InsightsPage()),
        GoRoute(path: '/livestock/animal/:id', builder: (_, s) => Text('animal ${s.pathParameters['id']}')),
        GoRoute(path: '/livestock/group/:id', builder: (_, s) => Text('group ${s.pathParameters['id']}')),
      ],
    );
    await t.pumpWidget(
      ProviderScope(
        overrides: [
          insightsRepositoryProvider.overrideWithValue(_Alerts()),
          orgAccessProvider.overrideWith(() => _Access(const OrgAccess(codes: {'alerts.view'}))),
        ],
        child: MaterialApp.router(
          routerConfig: router,
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
        ),
      ),
    );
    await t.pumpAndSettle();
    await t.tap(find.text('Urea: below minimum stock'));
    await t.pumpAndSettle();
    expect(find.text('Urea: below minimum stock'), findsOneWidget, reason: 'no page for stock alerts here');
    await t.tap(find.text('MH-104: milk 42% below her 7-day average'));
    await t.pumpAndSettle();
    expect(find.text('animal a1'), findsOneWidget);
    router.pop();
    await t.pumpAndSettle();
    await t.tap(find.text('Layers: 6 died on 8 Dec (2%)'));
    await t.pumpAndSettle();
    expect(find.text('group g9'), findsOneWidget);
  });
}

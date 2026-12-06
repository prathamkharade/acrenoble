import 'package:app/core/access/org_access.dart';
import 'package:app/core/network/api_exception.dart';
import 'package:app/features/insights/data/insights_repository.dart';
import 'package:app/features/insights/presentation/insights_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Repo extends InsightsRepository {
  _Repo({this.batches = const [], List<Map<String, dynamic>>? alerts, this.fail = false})
    : alertList = alerts ?? [],
      super(Dio());
  final List<Map<String, dynamic>> batches;
  final List<Map<String, dynamic>> alertList;
  final bool fail;
  final changes = <String>[];
  int recomputes = 0;

  @override
  Future<List<Map<String, dynamic>>> summary() async {
    if (fail) throw ApiException('server_error', 'Server down', status: 500);
    return batches;
  }

  @override
  Future<List<Map<String, dynamic>>> recompute() async {
    recomputes++;
    return batches;
  }

  @override
  Future<List<Map<String, dynamic>>> alerts() async => List.of(alertList);

  @override
  Future<void> setAlert(Map<String, dynamic> alert, String status) async {
    changes.add('${alert['id']}:$status');
    alertList.removeWhere((a) => a['id'] == alert['id']);
  }
}

class _Access extends OrgAccessController {
  _Access(this.codes);
  final Set<String> codes;
  @override
  Future<OrgAccess> build() async => OrgAccess(codes: codes);
}

Widget _app(_Repo repo, Set<String> codes) => ProviderScope(
  overrides: [insightsRepositoryProvider.overrideWithValue(repo), orgAccessProvider.overrideWith(() => _Access(codes))],
  child: const MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: InsightsPage(),
  ),
);

Map<String, dynamic> _m(num? v, {double c = 1, List<Map<String, dynamic>> missing = const []}) => {
  'value': v,
  'unit': '',
  'completeness': c,
  'missing': missing,
};

void main() {
  testWidgets('crop card: values, partial note, each missing reason once; no money keys → no money tiles', (t) async {
    final area = {'code': 'area_missing', 'entity': 'field', 'id': 'f1', 'label': 'Area of Field F1 not entered'};
    await t.pumpWidget(
      _app(
        _Repo(
          batches: [
            {
              'id': 'b1',
              'name': 'Mango 2026',
              'crop': 'Mango',
              'metrics': {
                'yield_kg': _m(400),
                'yield_per_acre': _m(null, c: 0, missing: [area]),
                'area_acres': _m(null, c: 0, missing: [area]),
                'cost_per_kg': _m(12.5, c: 0.5),
              },
            },
          ],
        ),
        {'reports.view'},
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('400 kg'), findsOneWidget);
    expect(find.text('– kg'), findsOneWidget);
    expect(find.text('12.50'), findsOneWidget);
    expect(find.text('Area of Field F1 not entered'), findsOneWidget);
    expect(find.text('based on 50% of the data'), findsOneWidget);
    expect(find.text('Profit'), findsNothing, reason: 'no see_money → server leaves profit out');
    expect(find.text('Alerts'), findsNothing, reason: 'no alerts.view');
  });

  testWidgets('empty, not-yet-computed and error states; Update now recomputes', (t) async {
    final repo = _Repo(
      batches: [
        {'id': 'b2', 'name': 'Onion', 'crop': 'Onion', 'metrics': <String, dynamic>{}},
      ],
    );
    await t.pumpWidget(_app(repo, {'reports.view'}));
    await t.pumpAndSettle();
    expect(find.text('Not calculated yet. Tap Update now.'), findsOneWidget);
    await t.tap(find.byKey(const Key('insights-recompute')));
    await t.pumpAndSettle();
    expect(repo.recomputes, 1);

    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(_app(_Repo(), {'reports.view'}));
    await t.pumpAndSettle();
    expect(find.text('No crop batches this year'), findsOneWidget);

    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(_app(_Repo(fail: true), {'reports.view'}));
    await t.pumpAndSettle();
    expect(find.text('Server down'), findsOneWidget);
  });

  testWidgets('alerts: only with alerts.view; actions only with alerts.edit; resolve removes it', (t) async {
    List<Map<String, dynamic>> alerts() => [
      {'id': 'a1', 'rule': 'stock_low', 'severity': 'medium', 'status': 'open', 'version': 1, 'title': 'Urea: below minimum stock'},
    ];
    await t.pumpWidget(_app(_Repo(alerts: alerts()), {'alerts.view'}));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('insights-recompute')), findsNothing, reason: 'no reports.view');
    expect(find.text('Urea: below minimum stock'), findsOneWidget);
    expect(find.byKey(const Key('alert-menu-stock_low')), findsNothing);

    final repo = _Repo(alerts: alerts());
    await t.pumpWidget(const SizedBox());
    await t.pumpWidget(_app(repo, {'alerts.view', 'alerts.edit'}));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('alert-menu-stock_low')));
    await t.pumpAndSettle();
    await t.tap(find.text('Resolve'));
    await t.pumpAndSettle();
    expect(repo.changes, ['a1:resolved']);
    expect(find.text('No alerts. All clear.'), findsOneWidget);
  });
}

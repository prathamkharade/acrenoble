import 'package:app/core/network/api_exception.dart';
import 'package:app/features/admin/data/admin_repository.dart';
import 'package:app/features/admin/presentation/admin_legal.dart';
import 'package:dio/dio.dart';
import 'package:flutter_dotenv/flutter_dotenv.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

// Admin → Legal pages: shows what is still blank, sends only changed details (a cleared one as null), shows the
// server's field errors, and is read-only for support.

const _keys = [
  'operator_name',
  'operator_address',
  'privacy_email',
  'support_email',
  'host_provider',
  'messaging_providers',
  'grievance_name',
  'grievance_email',
  'grievance_address',
  'prices_terms',
  'liability_cap',
  'jurisdiction_city',
];

class _Repo extends AdminRepository {
  _Repo() : super(Dio());
  Map<String, dynamic> values = {'operator_name': 'Acre Noble LLP', 'jurisdiction_city': 'Pune'};
  int version = 3;
  final saves = <(Map<String, String?>, int)>[];
  bool refuseEmail = false;

  Map<String, dynamic> get _state => {
    'values': values,
    'version': version,
    'missing': [
      for (final k in _keys)
        if ((values[k] ?? '') == '') k,
    ],
    'fields': [
      for (final k in _keys) {'key': k, 'max': 200, 'pages': 'both'},
    ],
  };

  @override
  Future<Map<String, dynamic>> legal() async => _state;

  @override
  Future<Map<String, dynamic>> saveLegal(Map<String, String?> changes, int v) async {
    saves.add((changes, v));
    if (refuseEmail) {
      throw ApiException('validation_failed', 'Check the highlighted fields', fields: {'privacy_email': 'invalid'});
    }
    values = {...values, ...changes}..removeWhere((_, x) => x == null);
    version++;
    return _state;
  }
}

Future<_Repo> _pump(WidgetTester t, {bool canEdit = true, _Repo? repo}) async {
  final r = repo ?? _Repo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [adminRepositoryProvider.overrideWithValue(r)],
      child: MaterialApp(
        home: Scaffold(body: LegalTab(canEdit: canEdit)),
      ),
    ),
  );
  await t.pumpAndSettle();
  return r;
}

void main() {
  setUpAll(
    () => dotenv.loadFromString(
      envString: 'PRIVACY_URL=https://app.example.com/privacy.html\nTERMS_URL=https://app.example.com/terms.html',
    ),
  );

  testWidgets('shows what is blank, saves only changes, a cleared value as null', (t) async {
    final r = await _pump(t);
    expect(find.text('10 of 12 details still blank (shown as FILL-IN)'), findsOneWidget);
    expect(t.widget<TextField>(find.byKey(const Key('legal-operator_name'))).controller!.text, 'Acre Noble LLP');
    await t.enterText(find.byKey(const Key('legal-privacy_email')), ' privacy@acrenoble.in ');
    await t.scrollUntilVisible(
      find.byKey(const Key('legal-jurisdiction_city')),
      200,
      scrollable: find.descendant(of: find.byKey(const Key('legal-list')), matching: find.byType(Scrollable)).first,
    );
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('legal-jurisdiction_city')), '');
    await t.tap(find.byKey(const Key('legal-save')));
    await t.pumpAndSettle();
    expect(r.saves.single.$1, {'privacy_email': 'privacy@acrenoble.in', 'jurisdiction_city': null});
    expect(r.saves.single.$2, 3);
    await t.drag(find.byKey(const Key('legal-list')), const Offset(0, 3000));
    await t.pumpAndSettle();
    expect(find.text('10 of 12 details still blank (shown as FILL-IN)'), findsOneWidget);
    expect(find.textContaining('Saved'), findsOneWidget);
  });

  testWidgets('nothing changed: nothing sent', (t) async {
    final r = await _pump(t);
    await t.tap(find.byKey(const Key('legal-save')));
    await t.pumpAndSettle();
    expect(r.saves, isEmpty);
    expect(find.text('Nothing changed'), findsOneWidget);
  });

  testWidgets('server field error shows under the field', (t) async {
    final r = await _pump(t, repo: _Repo()..refuseEmail = true);
    await t.enterText(find.byKey(const Key('legal-privacy_email')), 'nope');
    await t.tap(find.byKey(const Key('legal-save')));
    await t.pumpAndSettle();
    expect(r.saves, hasLength(1));
    expect(find.text('Not an email address'), findsOneWidget);
  });

  testWidgets('all filled: green status', (t) async {
    await _pump(t, repo: _Repo()..values = {for (final k in _keys) k: 'x@y'});
    expect(find.text('All 12 details filled'), findsOneWidget);
  });

  testWidgets('support: read-only, no save', (t) async {
    await _pump(t, canEdit: false);
    expect(find.byKey(const Key('legal-save')), findsNothing);
    expect(t.widget<TextField>(find.byKey(const Key('legal-operator_name'))).readOnly, isTrue);
  });
}

import 'package:app/core/network/api_exception.dart';
import 'package:app/features/admin/data/admin_repository.dart';
import 'package:app/features/admin/presentation/admin_demo.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

// Admin → Farms → Demo farm card: status line, reset only for super_admin and only when the demo is on,
// confirm first, new built time after the reset, the server's message when it is refused.

class _Repo extends AdminRepository {
  _Repo({this.enabled = true}) : super(Dio());
  final bool enabled;
  int resets = 0;
  String? refuse;
  String built = '2026-12-08T21:30:00Z';

  Map<String, dynamic> get _s => {'enabled': enabled, 'code': 'demo', 'built_at': built};

  @override
  Future<Map<String, dynamic>> demoStatus() async => _s;

  @override
  Future<Map<String, dynamic>> resetDemo() async {
    if (refuse != null) throw ApiException('demo_reset_running', refuse!);
    resets++;
    built = '2026-12-09T05:00:00Z';
    return _s;
  }
}

Future<void> _pump(WidgetTester t, _Repo repo, {bool canReset = true}) async {
  await t.pumpWidget(
    ProviderScope(
      overrides: [adminRepositoryProvider.overrideWithValue(repo)],
      child: MaterialApp(
        home: Scaffold(body: DemoCard(canReset: canReset)),
      ),
    ),
  );
  await t.pumpAndSettle();
}

void main() {
  testWidgets('super admin resets the demo after confirming; the card shows the new time', (t) async {
    final repo = _Repo();
    await _pump(t, repo);
    expect(find.textContaining('demo.reviewer'), findsOneWidget);
    final before = t.widget<Text>(find.byKey(const Key('demo-status'))).data;

    await t.tap(find.byKey(const Key('demo-reset')));
    await t.pumpAndSettle();
    await t.tap(find.text('Cancel'));
    await t.pumpAndSettle();
    expect(repo.resets, 0, reason: 'cancel does nothing');

    await t.tap(find.byKey(const Key('demo-reset')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('demo-reset-confirm')));
    await t.pumpAndSettle();
    expect(repo.resets, 1);
    expect(find.text('Demo farm is fresh again'), findsOneWidget);
    expect(t.widget<Text>(find.byKey(const Key('demo-status'))).data, isNot(before));
  });

  testWidgets('a refused reset shows the server message', (t) async {
    final repo = _Repo()..refuse = 'A reset is already running. Try again in a minute.';
    await _pump(t, repo);
    await t.tap(find.byKey(const Key('demo-reset')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('demo-reset-confirm')));
    await t.pumpAndSettle();
    expect(find.text('A reset is already running. Try again in a minute.'), findsOneWidget);
    expect(find.byKey(const Key('demo-reset')), findsOneWidget, reason: 'the button is back');
  });

  testWidgets('support sees the status but no reset button', (t) async {
    await _pump(t, _Repo(), canReset: false);
    expect(find.byKey(const Key('demo-card')), findsOneWidget);
    expect(find.byKey(const Key('demo-reset')), findsNothing);
  });

  testWidgets('demo off on the server: says how to turn it on, no button', (t) async {
    await _pump(t, _Repo(enabled: false));
    expect(find.textContaining('DEMO_ENABLED'), findsOneWidget);
    expect(find.byKey(const Key('demo-reset')), findsNothing);
  });

  testWidgets('fits a small phone at text x1.5 without overflow', (t) async {
    t.view.physicalSize = const Size(320, 640);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.reset);
    await t.pumpWidget(
      ProviderScope(
        overrides: [adminRepositoryProvider.overrideWithValue(_Repo())],
        child: const MaterialApp(
          home: MediaQuery(
            data: MediaQueryData(size: Size(320, 640), textScaler: TextScaler.linear(1.5)),
            child: Scaffold(body: DemoCard(canReset: true)),
          ),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('demo-reset')), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}

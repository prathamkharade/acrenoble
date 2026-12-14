// Play Store phone screenshots from the demo farm (Part 8b of docs/GO_LIVE.md).
// Signs in as demo.reviewer and opens each screen through the router. For each it prints "E2E SHOT <name>" and
// holds still while the runner script takes an `adb screencap` (in-app capture fails on the emulator's software
// GPU). The PNGs land in docs/store/screenshots/.
// Run (~3 min after the build):
//   E2E_TEST=store_screenshots bash tool/e2e_android.sh
import 'package:app/app/app.dart';
import 'package:app/app/router.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

const _demoPassword = String.fromEnvironment('E2E_DEMO_PASSWORD');

/// (file name, route, rows to tap in turn after the route): the order is the order on the store listing.
const _shots = [
  ('02_work', '/work', <String>[]),
  ('03_harvest_lots', '/settings/harvest', <String>[]),
  ('04_money', '/money', <String>[]),
  ('05_books', '/money/books', <String>[]),
  ('06_animals', '/livestock', <String>[]),
  ('07_insights', '/settings/insights', <String>[]),
];

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('store screenshots', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  expect(_demoPassword.length >= 12, true, reason: 'pass --dart-define=E2E_DEMO_PASSWORD');
  await startApp();
  step('sign in as demo.reviewer');
  await signIn(t, 'demo.reviewer', _demoPassword);
  await pumpUntil(t, find.text('Today'), timeout: const Duration(seconds: 60));
  await _idle(t, seconds: 6);

  final router = ProviderScope.containerOf(t.element(find.byType(App))).read(routerProvider);

  for (final (name, route, open) in _shots) {
    step('screen $name ($route)');
    router.go(route);
    await _idle(t, seconds: 6);
    for (final row in open) {
      await t.tap(find.text(row).first);
      await _idle(t, seconds: 6);
    }
    debugPrint('E2E SHOT $name');
    await Future<void>.delayed(const Duration(seconds: 4)); // the runner captures the screen now
  }
  debugPrint('E2E SHOTS DONE');
  await Future<void>.delayed(const Duration(seconds: 3));
}

/// Lets lists load and animations finish without pumpAndSettle (spinners and maps can animate forever).
Future<void> _idle(WidgetTester t, {required int seconds}) async {
  for (var i = 0; i < seconds * 10; i++) {
    await t.pump(const Duration(milliseconds: 100));
  }
  for (var i = 0; i < 50 && find.byType(CircularProgressIndicator).evaluate().isNotEmpty; i++) {
    await t.pump(const Duration(milliseconds: 200));
  }
}

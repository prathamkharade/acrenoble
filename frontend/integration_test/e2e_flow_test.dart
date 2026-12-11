// End-to-end test for milestones M0–M10: the real app (Android emulator locally, Chrome in CI) against the real API.
//
// UI steps drive screens that exist; steps whose screens are not built yet (role/member editor,
// farmer catalogue picker) call the API with the user's own login and are marked [API].
//
// Needs: Postgres + `task api` (CORS_ORIGINS must include http://localhost:5000), a super admin
// made with `app create-admin` (its otpauth URI holds the TOTP secret), chromedriver on 4444:
//   flutter drive --driver=test_driver/integration_test.dart --target=integration_test/e2e_flow_test.dart \
//     -d chrome --web-port 5000 --web-browser-flag=--headless=new \
//     --dart-define=E2E_ADMIN_USER=e2eadmin --dart-define=E2E_ADMIN_PASSWORD=... --dart-define=E2E_TOTP_SECRET=...
// CI runs exactly this (.github/workflows/ci.yml, job e2e-web).
import 'dart:async';
import 'dart:ui' show PlatformDispatcher;

import 'package:app/app/app.dart';
import 'package:app/bootstrap.dart';
import 'package:app/core/config/env.dart';
import 'package:crypto/crypto.dart';
import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const _adminUser = String.fromEnvironment('E2E_ADMIN_USER');
const _adminPassword = String.fromEnvironment('E2E_ADMIN_PASSWORD');
const _totpSecret = String.fromEnvironment('E2E_TOTP_SECRET');
const _newPassword = 'e2e-owner-password-1';

Future<void> pumpUntil(WidgetTester t, Finder f, {Duration timeout = const Duration(seconds: 20)}) async {
  final end = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(end)) {
    await t.pump(const Duration(milliseconds: 200));
    if (f.evaluate().isNotEmpty) return;
  }
  // Describe the screen so a failed run explains itself (no screenshot needed).
  final inputs = find
      .byType(EditableText)
      .evaluate()
      .map((e) => '"${(e.widget as EditableText).controller.text}"')
      .join(', ');
  final menu = find
      .byType(MenuItemButton)
      .evaluate()
      .map((e) => (e.widget as MenuItemButton).child)
      .whereType<Text>()
      .map((t) => t.data)
      .join(', ');
  final pickers = find
      .byType(DropdownMenu<String>)
      .evaluate()
      .map((e) {
        final d = e.widget as DropdownMenu<String>;
        return '${d.dropdownMenuEntries.length} entries (${d.dropdownMenuEntries.take(8).map((x) => x.label).join('/')})';
      })
      .join('; ');
  final focus = FocusManager.instance.primaryFocus?.toString() ?? 'none';
  throw TestFailure(
    'Timed out waiting for $f\n  inputs: [$inputs]\n  menu items: [$menu]\n  pickers: [$pickers]\n  focus: $focus',
  );
}

/// Fixed pumps instead of pumpAndSettle, which never returns while a progress spinner animates.
Future<void> settle(WidgetTester t) async {
  for (var i = 0; i < 10; i++) {
    await t.pump(const Duration(milliseconds: 100));
  }
}

/// Last step reached; included in the failure message (on web, prints stay in the browser console).
var _reached = 'start';

/// Debugging aid: --dart-define=E2E_STOP_AFTER=STEP_NAME ends the flow (as a pass) when that step starts.
const _stopAfter = String.fromEnvironment('E2E_STOP_AFTER');

class _Stop implements Exception {}

/// Debugging aid: --dart-define=E2E_FAIL_AFTER=STEP_NAME fails there (checks that failures are reported).
const _failAfter = String.fromEnvironment('E2E_FAIL_AFTER');

/// In the browser, enterText does not reliably move focus first; tap the field, then type.
Future<void> typeInto(WidgetTester t, Finder field, String text) async {
  await t.tap(field);
  await t.pump(const Duration(milliseconds: 200));
  await t.enterText(field, text);
  await t.pump(const Duration(milliseconds: 200));
}

/// Picks [label] from a filterable DropdownMenu: type a filter, reopen the menu if the browser closed it, tap.
Future<void> pickFromMenu(WidgetTester t, String filter, String label) async {
  final picker = find.byType(DropdownMenu<String>);
  final item = find.widgetWithText(MenuItemButton, label);
  await typeInto(t, picker, filter);
  if (item.evaluate().isEmpty) {
    await t.tap(picker);
    await settle(t);
  }
  await pumpUntil(t, item);
  await t.tap(item);
  await settle(t);
}

/// Waits until no snackbar is showing (they sit over bottom-right buttons for ~4 s).
Future<void> noSnackBar(WidgetTester t) async {
  final end = DateTime.now().add(const Duration(seconds: 15));
  while (find.byType(SnackBar).evaluate().isNotEmpty && DateTime.now().isBefore(end)) {
    await t.pump(const Duration(milliseconds: 250));
  }
}

void step(String s) {
  if (s == _stopAfter) throw _Stop();
  if (s == _failAfter) throw TestFailure('forced failure at "$s"');
  _reached = s;
  debugPrint('E2E STEP: $s');
}

// ---- TOTP (RFC 6238, SHA-1, 30 s, 6 digits) — the server rejects a code used twice,
// so each sign-in waits for a fresh time step.
int _lastStep = -1;

List<int> _base32(String s) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  var bits = 0, value = 0;
  final out = <int>[];
  for (final ch in s.toUpperCase().replaceAll('=', '').split('')) {
    value = (value << 5) | alphabet.indexOf(ch);
    bits += 5;
    if (bits >= 8) {
      out.add((value >> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  return out;
}

Future<String> freshTotp() async {
  var step = DateTime.now().millisecondsSinceEpoch ~/ 30000;
  while (step <= _lastStep) {
    await Future<void>.delayed(const Duration(seconds: 1));
    step = DateTime.now().millisecondsSinceEpoch ~/ 30000;
  }
  _lastStep = step;
  final msg = List<int>.generate(8, (i) => (step >> (8 * (7 - i))) & 0xff);
  final h = Hmac(sha1, _base32(_totpSecret)).convert(msg).bytes;
  final o = h.last & 0x0f;
  final bin = ((h[o] & 0x7f) << 24) | (h[o + 1] << 16) | (h[o + 2] << 8) | h[o + 3];
  return (bin % 1000000).toString().padLeft(6, '0');
}

// ---- API helper for steps without a screen yet
class Api {
  Api._(this.token);
  final String token;
  static final _dio = Dio(BaseOptions(baseUrl: Env.apiBaseUrl, validateStatus: (_) => true));

  /// The API allows 10 sign-in requests per minute per IP (a security control the test respects):
  /// on 429, wait and retry like a patient user.
  static Future<Response<Map<String, dynamic>>> _patient(Future<Response<Map<String, dynamic>>> Function() send) async {
    for (var i = 0; ; i++) {
      final r = await send();
      if (r.statusCode != 429 || i == 8) return r;
      await Future<void>.delayed(const Duration(seconds: 15));
    }
  }

  /// Platform admin sign-in for API calls (password + a fresh TOTP code).
  static Future<Api> loginAdmin() async {
    final code = await freshTotp();
    final r = await _patient(
      () => _dio.post<Map<String, dynamic>>(
        '/v1/auth/login',
        data: {'username': _adminUser, 'password': _adminPassword, 'totp_code': code},
      ),
    );
    expect(r.statusCode, 200, reason: 'admin login: ${r.data}');
    return Api._(r.data!['access_token'] as String);
  }

  /// A sensor posting with its device token (no user session).
  static Future<(int, Map<String, dynamic>)> ingest(String deviceToken, Object body) async {
    final r = await _dio.post<Map<String, dynamic>>(
      '/v1/ingest',
      data: body,
      options: Options(headers: {'Authorization': 'Bearer $deviceToken'}),
    );
    return (r.statusCode!, r.data ?? const <String, dynamic>{});
  }

  /// A device call with its token (M10b: pull commands, ack).
  static Future<(int, Map<String, dynamic>)> device(
    String deviceToken,
    String method,
    String path, [
    Object? body,
  ]) async {
    final r = await _dio.request<Map<String, dynamic>>(
      path,
      data: body,
      options: Options(method: method, headers: {'Authorization': 'Bearer $deviceToken'}),
    );
    return (r.statusCode!, r.data ?? const <String, dynamic>{});
  }

  static Future<Api> login(String username, String password) async {
    final r = await _patient(
      () => _dio.post<Map<String, dynamic>>('/v1/auth/login', data: {'username': username, 'password': password}),
    );
    expect(r.statusCode, 200, reason: 'login $username: ${r.data}');
    return Api._(r.data!['access_token'] as String);
  }

  Future<(int, Map<String, dynamic>)> call(String method, String path, [Object? body]) async {
    final r = await _patient(
      () => _dio.request<Map<String, dynamic>>(
        path,
        data: body,
        options: Options(method: method, headers: {'Authorization': 'Bearer $token'}),
      ),
    );
    return (r.statusCode!, r.data ?? const <String, dynamic>{});
  }
}

// ---- UI steps
Future<void> signIn(WidgetTester t, String username, String password, {bool totp = false}) async {
  await pumpUntil(t, find.widgetWithText(TextField, 'Username'));
  await typeInto(t, find.widgetWithText(TextField, 'Username'), username);
  await typeInto(t, find.widgetWithText(TextField, 'Password'), password);
  await _tapSignIn(t);
  if (totp) {
    await pumpUntil(t, find.widgetWithText(TextField, '6-digit code'));
    await typeInto(t, find.widgetWithText(TextField, '6-digit code'), await freshTotp());
    await _tapSignIn(t, refreshTotp: true);
  }
}

/// After sign-in the app returns to the previous page (e.g. Settings, which links to the panel).
Future<void> openAdminPanel(WidgetTester t) async {
  await pumpUntil(t, find.text('Admin panel'));
  if (find.text('Farms').evaluate().isEmpty) {
    await t.tap(find.text('Admin panel').first);
    await pumpUntil(t, find.text('Farms'));
  }
}

/// Taps "Sign in"; if the server rate-limits (10/min per IP), waits and tries again.
Future<void> _tapSignIn(WidgetTester t, {bool refreshTotp = false}) async {
  for (var i = 0; i < 8; i++) {
    await t.tap(find.widgetWithText(FilledButton, 'Sign in'));
    await settle(t);
    await t.pump(const Duration(seconds: 1));
    if (find.textContaining('Too many requests').evaluate().isEmpty) return;
    await Future<void>.delayed(const Duration(seconds: 15));
    await t.pump(const Duration(seconds: 5)); // let the snackbar go
    if (refreshTotp) await typeInto(t, find.widgetWithText(TextField, '6-digit code'), await freshTotp());
  }
}

/// The More list is lazy and keeps its scroll position, and it grew in M10c-B8 (Ask your farm): from the top, scroll
/// down until the tile is built, then bring it into view.
Future<void> revealMore(WidgetTester t, String key) async {
  await pumpUntil(t, find.byType(ListView));
  await t.fling(find.byType(ListView).first, const Offset(0, 2000), 3000);
  await settle(t);
  for (var i = 0; i < 20 && find.byKey(Key(key)).evaluate().isEmpty; i++) {
    await t.drag(find.byType(ListView).first, const Offset(0, -200));
    await settle(t);
  }
  await t.ensureVisible(find.byKey(Key(key)));
  await settle(t);
}

Future<void> signOutFromSettings(WidgetTester t) async {
  await pumpUntil(t, find.byType(ListView));
  await t.scrollUntilVisible(find.text('Sign out'), 200, scrollable: find.byType(Scrollable).last);
  // The longer More list (Ask your farm, M10c-B8) can leave Sign out under the bottom bar, where a tap lands on
  // the bar: call the row's action instead (signing out is not what this helper tests).
  await t.pumpAndSettle();
  t.widget<ListTile>(find.ancestor(of: find.text('Sign out').first, matching: find.byType(ListTile)).first).onTap!();
  await pumpUntil(t, find.widgetWithText(TextField, 'Username'));
}

Future<void> tapMenu(WidgetTester t, String rowText, String tooltip, String action) async {
  final row = find.ancestor(of: find.textContaining(rowText), matching: find.byType(ListTile)).first;
  // The list may still be moving (tab slide, refresh): if the menu did not open, tap again.
  for (var i = 0; i < 3 && find.text(action).evaluate().isEmpty; i++) {
    await settle(t);
    await t.tap(find.descendant(of: row, matching: find.byTooltip(tooltip)));
    await settle(t);
  }
  await pumpUntil(t, find.text(action));
  await t.tap(find.text(action).last);
}

/// Enrols a farm through the admin UI and returns (username, temporary password).
Future<(String, String)> enrolViaUi(WidgetTester t, String code) async {
  await t.tap(find.text('Enrol farm'));
  await pumpUntil(t, find.widgetWithText(TextField, 'Farm code (username prefix)'));
  await typeInto(t, find.widgetWithText(TextField, 'Farm code (username prefix)'), code);
  await typeInto(t, find.widgetWithText(TextField, 'Farm name'), 'E2E farm $code');
  step('enrol: pick state');
  await pickFromMenu(t, 'Mahar', 'Maharashtra');
  step('enrol: owner fields');
  await typeInto(t, find.widgetWithText(TextField, 'Owner name'), 'Owner $code');
  await typeInto(t, find.widgetWithText(TextField, 'Owner login (after the dot)'), 'owner');
  await t.tap(find.text('The owner is 18 or older'));
  step('enrol: submit');
  await t.tap(find.widgetWithText(FilledButton, 'Enrol'));
  await pumpUntil(t, find.text('Temporary password'));
  step('enrol: read password');
  final text = t.widget<SelectableText>(find.byType(SelectableText)).data!;
  final user = RegExp(r'Username: (\S+)').firstMatch(text)!.group(1)!;
  final pw = RegExp(r'Password: (\S+)').firstMatch(text)!.group(1)!;
  await t.tap(find.text('Done'));
  await pumpUntil(t, find.textContaining(code));
  return (user, pw);
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'M0–M10b: enrol, permissions, farm, tasks, stock, spray, money, harvest, sales, trace, machines, weather, insights, cover, sensors, pump control',
    (t) async {
      try {
        await _flow(t);
      } on _Stop {
        return;
      } catch (e, st) {
        debugPrint('E2E STACK: $st');
        // Debugging aid: --dart-define=E2E_HOLD_ON_FAIL=SECONDS keeps the page open for a DevTools screenshot.
        const hold = int.fromEnvironment('E2E_HOLD_ON_FAIL');
        if (hold > 0) await Future<void>.delayed(const Duration(seconds: hold));
        throw TestFailure('E2E failed after step "$_reached": ${e is TestFailure ? e.message : e}');
      }
    },
  );
}

Future<void> _flow(WidgetTester t) async {
  {
    expect(_totpSecret, isNotEmpty, reason: 'pass --dart-define=E2E_TOTP_SECRET');
    final run = DateTime.now().millisecondsSinceEpoch % 100000000;
    final codeA = 'e2ea$run', codeB = 'e2eb$run';
    final pesticide = 'E2E Neem $run';

    // bootstrap() installs the app's crash handlers; give error handling back to the test framework,
    // otherwise a failing expectation hangs the run instead of being reported.
    final onError = FlutterError.onError;
    final onPlatformError = PlatformDispatcher.instance.onError;
    await bootstrap(() => const App());
    FlutterError.onError = onError;
    PlatformDispatcher.instance.onError = onPlatformError;

    step('admin sign-in');
    // ===== M0: admin signs in with password + TOTP and lands in the admin panel
    await signIn(t, _adminUser, _adminPassword, totp: true);
    await openAdminPanel(t);

    step('enrol two farms');
    // M0: admin enrols two farms (UI) and gets each owner's temporary password
    final (ownerA, tempA) = await enrolViaUi(t, codeA);
    expect(ownerA, '$codeA.owner');
    final (ownerB, tempB) = await enrolViaUi(t, codeB);
    await t.tap(find.byTooltip('Settings'));
    await signOutFromSettings(t);

    step('owner forced password change');
    // M0: owner A must replace the temporary password before anything else (UI)
    await signIn(t, ownerA, tempA);
    await pumpUntil(t, find.text('Set your own password'));
    await typeInto(t, find.widgetWithText(TextField, 'Temporary or current password'), tempA);
    await typeInto(t, find.widgetWithText(TextField, 'New password'), _newPassword);
    await typeInto(t, find.widgetWithText(TextField, 'Repeat new password'), _newPassword);
    await t.tap(find.text('Save password'));
    await pumpUntil(t, find.text('Settings'));
    await settle(t); // Android animates the old page out: let the transition finish before checking it is gone
    expect(find.text('Set your own password'), findsNothing);
    expect(find.text('Admin panel'), findsNothing, reason: 'farmers never reach the admin panel');

    step('API role/member permissions');
    // [API] M0: role without money/member rights → member is denied; other org's ids → 404
    final a = await Api.login(ownerA, _newPassword);
    var (st, role) = await a.call('POST', '/v1/org/roles', {
      'name': 'Helper',
      'permissions': ['crops.view', 'catalog.view'],
      'see_money': false,
    });
    expect(st, 201, reason: '$role');
    final (st2, mem) = await a.call('POST', '/v1/org/members', {
      'name': 'Ravi',
      'login': 'ravi',
      'role_id': role['id'],
      'age_confirmed': true,
    });
    expect(st2, 201, reason: '$mem');
    final memTemp = await Api.login('$codeA.ravi', mem['temporary_password'] as String);
    (st, _) = await memTemp.call('POST', '/v1/auth/password/change', {
      'current_password': mem['temporary_password'],
      'new_password': _newPassword,
    });
    expect(st, 204);
    final ravi = await Api.login('$codeA.ravi', _newPassword);
    final (_, acc) = await ravi.call('GET', '/v1/org/access');
    expect(acc['see_money'], false);
    (st, _) = await ravi.call('GET', '/v1/org/members');
    expect(st, 404, reason: 'a module without .view does not exist for the member');

    final bTemp = await Api.login(ownerB, tempB);
    (st, _) = await bTemp.call('POST', '/v1/auth/password/change', {
      'current_password': tempB,
      'new_password': _newPassword,
    });
    expect(st, 204);
    final b = await Api.login(ownerB, _newPassword);
    (st, _) = await b.call('GET', '/v1/org/roles/${role['id']}');
    expect(st, 404, reason: "another org's ids answer 404");

    step('API farmer adds pesticide');
    // [API] M1: farmer A adds a pesticide → only org A sees it
    final (st3, item) = await a.call('POST', '/v1/catalog', {
      'kind': 'pesticide',
      'name': pesticide,
      'attrs': {'active_ingredient': 'Azadirachtin', 'phi_days': 3},
    });
    expect(st3, 201, reason: '$item');
    expect(item['status'], 'pending');
    bool sees(Map<String, dynamic> page) => (page['items'] as List).any((x) => (x as Map)['id'] == item['id']);
    expect(sees((await a.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isTrue);
    expect(sees((await b.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isFalse);

    step('admin approves in catalogue UI');
    // M1: admin approves it in the Catalogue review queue (UI)
    await t.tap(find.text('Settings').last);
    await signOutFromSettings(t);
    await signIn(t, _adminUser, _adminPassword, totp: true);
    await openAdminPanel(t);
    await t.tap(find.text('Catalogue'));
    await settle(t); // let the tab slide in before tapping inside it
    await pumpUntil(t, find.textContaining(pesticide));
    await tapMenu(t, pesticide, 'Actions', 'Approve');
    await pumpUntil(t, find.text('Approved'));

    step('API second org sees item');
    // [API] M1: now the second org sees it
    expect(sees((await b.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isTrue);

    step('lookup add + rename UI');
    // M1: add and rename a lookup value (UI); the new label is what every client receives
    await t.tap(find.text('Lookups'));
    await settle(t); // let the tab slide in before tapping inside it
    await pumpUntil(t, find.text('Choose a list to see and edit its values'));
    // the list chips scroll sideways (25+ lists): narrow them with the filter box first
    await t.enterText(find.widgetWithText(TextField, 'Filter lists'), 'Soil');
    await settle(t);
    await pumpUntil(t, find.widgetWithText(ChoiceChip, 'Soil type'));
    await t.tap(find.widgetWithText(ChoiceChip, 'Soil type'));
    await settle(t);
    await noSnackBar(t); // the outer page's snackbar covers this tab's add button
    await t.tap(find.byTooltip('Add value'));
    await pumpUntil(t, find.widgetWithText(TextField, 'Code (never changes)'));
    await typeInto(t, find.widgetWithText(TextField, 'Code (never changes)'), 'e2e$run');
    await typeInto(t, find.widgetWithText(TextField, 'English label'), 'E2E soil $run');
    await t.tap(find.text('Save'));
    // New values go to the end of the list; earlier runs make it longer than the screen, so scroll to it.
    await settle(t); // the list reloads; on a phone a seeded row like 'Loam' may be off-screen, so don't wait for one
    for (var i = 0; i < 30 && find.textContaining('E2E soil $run').evaluate().isEmpty; i++) {
      await t.drag(find.byType(ListView).last, const Offset(0, -300));
      await settle(t);
    }
    await t.drag(find.byType(ListView).last, const Offset(0, -300)); // past the add button (list has bottom padding)
    await settle(t);
    await pumpUntil(t, find.textContaining('E2E soil $run'));
    final row = find.ancestor(of: find.textContaining('E2E soil $run'), matching: find.byType(ListTile)).first;
    final menu = find.descendant(of: row, matching: find.byType(PopupMenuButton<String>));
    // M7 added lookup lists, so the chip row is taller and the new value can sit at the screen edge.
    await t.ensureVisible(menu);
    await settle(t);
    for (var i = 0; i < 3 && find.text('Rename').evaluate().isEmpty; i++) {
      await t.tap(menu, warnIfMissed: false);
      await t.pump(const Duration(seconds: 1));
      await settle(t);
    }
    await pumpUntil(t, find.text('Rename'));
    await t.tap(find.text('Rename'));
    await pumpUntil(t, find.widgetWithText(TextField, 'English label'));
    await typeInto(t, find.widgetWithText(TextField, 'English label'), 'E2E renamed $run');
    await t.tap(find.text('Save'));
    await pumpUntil(t, find.text('Renamed everywhere'));
    final (_, soil) = await a.call('GET', '/v1/ref/lookups/soil_type');
    final v = (soil['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == 'e2e$run');
    expect((v['labels'] as Map)['en'], 'E2E renamed $run');

    step('owner opens Today');
    // ===== M2 + M3: the owner works in the farmer app
    await t.tap(find.byTooltip('Settings'));
    await signOutFromSettings(t);
    await signIn(t, ownerA, _newPassword);
    await pumpUntil(t, find.text('Today')); // sign-in returns to the last page (Settings): open the Today tab
    await t.tap(find.text('Today').last);
    await pumpUntil(t, find.text('Nothing due today'));

    step('farm UI: add farm');
    // M2: add a farm in the Farm tab (UI); it opens its schematic map
    await t.tap(find.text('Farm').last);
    await pumpUntil(t, find.byKey(const Key('farm-add')));
    await t.tap(find.byKey(const Key('farm-add')));
    await pumpUntil(t, find.byKey(const Key('farm-name')));
    await typeInto(t, find.byKey(const Key('farm-name')), 'Home $run');
    await typeInto(t, find.byKey(const Key('farm-area')), '2');
    await t.tap(find.byKey(const Key('farm-save')));
    await pumpUntil(t, find.textContaining('Home $run'));
    final (_, farms) = await a.call('GET', '/v1/farms?q=${Uri.encodeQueryComponent('Home $run')}');
    final farmId = ((farms['items'] as List).single as Map)['id'] as String;

    step('API block/field/plot + overdue task');
    // [API] M2: block → field → plot (the map editor's add-shape flow is covered by widget tests)
    final (_, block) = await a.call('POST', '/v1/blocks', {'farm_id': farmId, 'name': 'North'});
    final (_, field) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'Field $run'});
    final (st4, plot) = await a.call('POST', '/v1/plots', {'field_id': field['id'], 'name': 'P1'});
    expect(st4, 201, reason: '$plot');
    final (_, types) = await a.call('GET', '/v1/ref/lookups/activity_type');
    String typeId(String code) =>
        ((types['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == code))['id'] as String;
    final (st5, lateTask) = await a.call('POST', '/v1/activities', {
      'field_id': field['id'],
      'type': typeId('spray'),
      'title': 'Late spray $run',
      'due_at': DateTime.now().toUtc().subtract(const Duration(days: 2)).toIso8601String(),
    });
    expect(st5, 201, reason: '$lateTask');

    step('record a task in the UI');
    // M3: "+ Record" from Today → activity with place + type (UI), through the Outbox
    await t.tap(find.text('Today').last);
    await pumpUntil(t, find.byKey(const Key('record')));
    await t.tap(find.byKey(const Key('record')));
    await pumpUntil(t, find.byKey(const Key('record-activity')));
    await t.tap(find.byKey(const Key('record-activity')));
    await pumpUntil(t, find.byKey(const Key('record-place')));
    await t.pump(const Duration(seconds: 2)); // structure sync + activity types load
    await settle(t);
    await t.tap(find.byKey(const Key('record-place')));
    await pumpUntil(t, find.textContaining('Field $run › P1'));
    await t.tap(find.textContaining('Field $run › P1').last);
    await settle(t);
    await t.tap(find.byKey(const Key('record-type')));
    await pumpUntil(t, find.text('Irrigation'));
    await t.tap(find.text('Irrigation').last);
    await settle(t);
    await typeInto(t, find.byKey(const Key('record-title')), 'Water P1 $run');
    await t.tap(find.byKey(const Key('record-save')));
    await pumpUntil(t, find.text('Saved'));

    step('Today shows overdue + new task');
    // M3: the overdue task appears in Today under "Overdue"; the new one (due today 18:00) is listed too
    await pumpUntil(t, find.text('Late spray $run'));
    await pumpUntil(t, find.text('Water P1 $run'));
    expect(find.textContaining('Overdue ('), findsOneWidget);
    final (_, tasks) = await a.call('GET', '/v1/activities?q=${Uri.encodeQueryComponent('Water P1 $run')}');
    final created = (tasks['items'] as List).single as Map;
    expect(created['plot_id'], plot['id']);
    expect(created['field_id'], field['id'], reason: 'ancestors derived from the plot');

    step('tick overdue task done');
    await t.tap(find.byKey(Key('done-${lateTask['id']}')));
    await settle(t);
    await pumpUntil(t, find.text('Water P1 $run'));
    expect(find.text('Late spray $run'), findsNothing);
    final (_, done) = await a.call('GET', '/v1/activities/${lateTask['id']}');
    expect(done['status'], 'done');
    expect(done['done_at'], isNotNull);

    step('Work tab lists open tasks');
    await t.tap(find.text('Work').last);
    await pumpUntil(t, find.text('Water P1 $run'));
    expect(find.text('Late spray $run'), findsNothing, reason: 'done tasks leave the open list');

    // ===== M4: stock, purchases with approval, inputs at FIFO, PHI
    step('stock UI: add item');
    await t.tap(find.text('Settings').last);
    await revealMore(t, 'more-stock');
    await settle(t);
    await t.tap(find.byKey(const Key('more-stock')));
    await pumpUntil(t, find.byKey(const Key('stock-add-item')));
    await settle(t);
    await t.tap(find.byKey(const Key('stock-add-item')));
    await pumpUntil(t, find.byKey(const Key('item-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('item-name')), 'Spraymax $run');
    await t.tap(find.byKey(const Key('item-category')));
    await pumpUntil(t, find.text('Pesticide'));
    await t.tap(find.text('Pesticide').last);
    await settle(t);
    await t.tap(find.text('kg').last); // unit picker
    await pumpUntil(t, find.text('l'));
    await t.tap(find.text('l').last);
    await settle(t);
    await t.tap(find.byKey(const Key('item-save')));
    await pumpUntil(t, find.text('Spraymax $run'));
    expect(find.text('0 l in stock'), findsOneWidget);
    final (_, items) = await a.call('GET', '/v1/items?q=${Uri.encodeQueryComponent('Spraymax $run')}');
    final itemId = ((items['items'] as List).single as Map)['id'] as String;

    step('API approvals on + storekeeper purchase');
    // [API] approvals on, purchase rule ≥ 10 000; a storekeeper (reports to the owner) buys 100 l @ 150 → pending
    final (_, org) = await a.call('GET', '/v1/org');
    (st, _) = await a.call('PATCH', '/v1/org/settings', {'approval_enabled': true, 'version': org['version']});
    expect(st, 200);
    (st, _) = await a.call('POST', '/v1/approval-rules', {'kind': 'purchase', 'min_amount': 10000});
    expect(st, 201);
    final (_, roles) = await a.call('GET', '/v1/org/roles');
    final skRole = (roles['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Storekeeper');
    final (st6, sk) = await a.call('POST', '/v1/org/members', {
      'name': 'Sanjay',
      'login': 'sanjay',
      'role_id': skRole['id'],
      'age_confirmed': true,
    });
    expect(st6, 201, reason: '$sk');
    final skTemp = await Api.login('$codeA.sanjay', sk['temporary_password'] as String);
    (st, _) = await skTemp.call('POST', '/v1/auth/password/change', {
      'current_password': sk['temporary_password'],
      'new_password': _newPassword,
    });
    expect(st, 204);
    final keeper = await Api.login('$codeA.sanjay', _newPassword);
    final (st7, purchase) = await keeper.call('POST', '/v1/purchases', {
      'submit': true,
      'lines': [
        {'item_id': itemId, 'qty': 100, 'price': 150},
      ],
    });
    expect(st7, 201, reason: '$purchase');
    expect(purchase['status'], 'pending');
    (st, _) = await keeper.call('POST', '/v1/purchases/${purchase['id']}/receive', {});
    expect(st, 409, reason: 'cannot receive before approval');

    step('approvals UI: owner approves');
    await t.tap(find.byTooltip('Back'));
    await revealMore(t, 'more-approvals');
    await settle(t);
    await t.tap(find.byKey(const Key('more-approvals')));
    await pumpUntil(t, find.textContaining('Requested by Sanjay'));
    await t.tap(find.byKey(Key('approve-${purchase['approval_id']}')));
    await pumpUntil(t, find.text('Nothing waiting for you'));
    final (_, approved) = await a.call('GET', '/v1/purchases/${purchase['id']}');
    expect(approved['status'], 'approved');

    step('stock UI: receive purchase');
    await t.tap(find.byTooltip('Back'));
    await revealMore(t, 'more-stock');
    await settle(t);
    await t.tap(find.byKey(const Key('more-stock')));
    await pumpUntil(t, find.text('Purchases'));
    await settle(t);
    await t.ensureVisible(find.text('Purchases')); // five tabs since M13-B3: it may be scrolled off
    await settle(t);
    await t.tap(find.text('Purchases'));
    await pumpUntil(t, find.byKey(Key('receive-${purchase['id']}')));
    await settle(t);
    await t.tap(find.byKey(Key('receive-${purchase['id']}')));
    await pumpUntil(t, find.textContaining('Received'));
    await t.ensureVisible(find.text('Items'));
    await settle(t);
    await t.tap(find.text('Items'));
    await pumpUntil(t, find.text('100 l in stock'));

    step('API spray with input + PHI blocks harvest');
    // [API] spray form has no chem fields yet: spray with label PHI 7 d uses 10 l at FIFO, harvest inside PHI → 422
    final (_, cat) = await a.call('POST', '/v1/catalog', {
      'kind': 'pesticide',
      'name': 'E2E-phi $run',
      'attrs': {'phi_days': 7, 'rei_hours': 24},
    });
    final (st8, spray) = await a.call('POST', '/v1/activities', {
      'field_id': field['id'],
      'type': typeId('spray'),
      'title': 'PHI spray $run',
      'chem': {'product_id': cat['id']},
    });
    expect(st8, 201, reason: '$spray');
    (st, _) = await a.call('POST', '/v1/activity-inputs/${spray['id']}', {'item_id': itemId, 'qty': 10});
    expect(st, 201);
    final (st9, sprayDone) = await a.call('PATCH', '/v1/activities/${spray['id']}', {
      'status': 'done',
      'version': spray['version'],
      'chem': {'product_id': cat['id'], 'ppe_confirmed': true},
    });
    expect(st9, 200, reason: '$sprayDone');
    final (_, inputs) = await a.call('GET', '/v1/activity-inputs/${spray['id']}');
    expect(((inputs['items'] as List).single as Map)['cost'], 1500, reason: '10 l × 150 FIFO');
    final (st10, harvest) = await a.call('POST', '/v1/activities', {
      'plot_id': plot['id'],
      'type': typeId('harvest'),
      'due_at': DateTime.now().toUtc().add(const Duration(days: 2)).toIso8601String(),
    });
    expect(st10, 422, reason: '$harvest');
    expect((harvest['error'] as Map)['code'], 'phi_active');
    expect((harvest['error'] as Map)['message'], contains('E2E-phi $run'));

    step('stock UI shows the issue');
    await t.tap(find.byTooltip('Back'));
    await revealMore(t, 'more-stock');
    await settle(t);
    await t.tap(find.byKey(const Key('more-stock')));
    await pumpUntil(t, find.text('90 l in stock'));

    step('record a spray in the UI');
    // "+ Record" → Spray → product (label PHI/REI shown) + dose; planned for today
    Future<void> openRecord(String type) async {
      await t.tap(find.text('Today').last);
      await pumpUntil(t, find.byKey(const Key('record')));
      await settle(t);
      await noSnackBar(t);
      // A tap during a closing dialog's animation (e.g. the PPE prompt) can be swallowed: retry a few times.
      for (var i = 0; i < 4 && find.byKey(const Key('record-activity')).evaluate().isEmpty; i++) {
        await t.tap(find.byKey(const Key('record')));
        for (var j = 0; j < 15 && find.byKey(const Key('record-activity')).evaluate().isEmpty; j++) {
          await t.pump(const Duration(milliseconds: 200));
        }
      }
      await pumpUntil(t, find.byKey(const Key('record-activity')));
      await t.tap(find.byKey(const Key('record-activity')));
      await pumpUntil(t, find.byKey(const Key('record-place')));
      await t.pump(const Duration(seconds: 2));
      await settle(t);
      await t.tap(find.byKey(const Key('record-place')));
      await pumpUntil(t, find.textContaining('Field $run › P1'));
      await t.tap(find.textContaining('Field $run › P1').last);
      await settle(t);
      await t.tap(find.byKey(const Key('record-type')));
      await pumpUntil(t, find.text(type));
      // The type menu scrolls on a phone (M7 added Maintenance): bring the item into view first.
      await t.ensureVisible(find.text(type).last);
      await settle(t);
      await t.tap(find.text(type).last);
      await settle(t);
    }

    await openRecord('Spray');
    await pumpUntil(t, find.byKey(const Key('record-product')));
    await t.tap(find.byKey(const Key('record-product')));
    await pumpUntil(t, find.text('E2E-phi $run'));
    await t.tap(find.text('E2E-phi $run').last);
    await settle(t);
    expect(find.textContaining('Wait 7 days before harvest'), findsOneWidget);
    await typeInto(t, find.byKey(const Key('record-dose')), '1.5');
    await typeInto(t, find.byKey(const Key('record-title')), 'UI spray $run');
    await t.tap(find.byKey(const Key('record-save')));
    await pumpUntil(t, find.text('UI spray $run'));
    // The row shows from the outbox before the server has it: poll.
    var uiSprays = <String, dynamic>{'items': <dynamic>[]};
    for (var i = 0; i < 50 && (uiSprays['items'] as List).isEmpty; i++) {
      await t.pump(const Duration(milliseconds: 200));
      uiSprays = (await a.call('GET', '/v1/activities?q=${Uri.encodeQueryComponent('UI spray $run')}')).$2;
    }
    final uiSpray = (uiSprays['items'] as List).single as Map;
    expect((uiSpray['chem'] as Map)['product_id'], cat['id']);
    expect((uiSpray['chem'] as Map)['phi_days'], 7, reason: 'label PHI copied by the server');

    step('tick spray done: PPE prompt');
    await noSnackBar(t);
    await t.scrollUntilVisible(
      find.byKey(Key('done-${uiSpray['id']}')),
      150,
      scrollable: find.byType(Scrollable).first,
    );
    await settle(t);
    await t.tap(find.byKey(Key('done-${uiSpray['id']}')));
    await pumpUntil(t, find.byKey(const Key('ppe-yes')));
    await t.tap(find.byKey(const Key('ppe-yes')));
    await settle(t);
    final (_, sprayed) = await a.call('GET', '/v1/activities/${uiSpray['id']}');
    expect(sprayed['status'], 'done');
    expect((sprayed['chem'] as Map)['ppe_confirmed'], true);

    step('harvest in UI refused inside PHI');
    await openRecord('Harvest');
    await typeInto(t, find.byKey(const Key('record-title')), 'Pick P1 $run');
    await t.tap(find.byKey(const Key('record-save')));
    await pumpUntil(t, find.textContaining('waiting period (PHI)'));
    expect(
      find.byKey(const Key('record-save')),
      findsOneWidget,
      reason: 'the form stays open so the user can change the date',
    );
    final (_, picks) = await a.call('GET', '/v1/activities?q=${Uri.encodeQueryComponent('Pick P1 $run')}');
    expect(picks['items'], isEmpty);

    // ===== M5: workers, ledger (advance 5000 → repay 2000 → balance 3000), attendance
    step('money UI: add worker');
    await noSnackBar(t);
    await t.tap(find.byTooltip('Close'));
    await settle(t);
    await t.tap(find.text('Money').last);
    await pumpUntil(t, find.byKey(const Key('money-add-worker')));
    await settle(t);
    await t.tap(find.byKey(const Key('money-add-worker')));
    await pumpUntil(t, find.byKey(const Key('worker-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('worker-name')), 'Ramesh $run');
    await typeInto(t, find.byKey(const Key('worker-wage')), '400');
    await t.tap(find.byKey(const Key('worker-save')));
    await pumpUntil(t, find.text('Ramesh $run'));

    step('money UI: give 5000, received 2000');
    Future<void> money(String button, String amount, String shows) async {
      await t.tap(find.byKey(Key(button)));
      await pumpUntil(t, find.byKey(const Key('money-amount')));
      await settle(t);
      await typeInto(t, find.byKey(const Key('money-amount')), amount);
      await t.tap(find.byKey(const Key('money-save')));
      await pumpUntil(t, find.textContaining(shows));
      await settle(t);
    }

    await t.tap(find.text('Ramesh $run'));
    await pumpUntil(t, find.byKey(const Key('ledger-give')));
    await settle(t);
    await money('ledger-give', '5000', 'Advance');
    await money('ledger-received', '2000', 'Paid back');
    await pumpUntil(t, find.textContaining('3,000'));
    expect(find.textContaining('Owes'), findsOneWidget);
    final (_, people) = await a.call('GET', '/v1/people?q=${Uri.encodeQueryComponent('Ramesh $run')}');
    final ramesh = (people['items'] as List).single as Map;
    expect(ramesh['balance'], 3000);
    final (_, ledger) = await a.call('GET', '/v1/worker-ledger?filter[person_id]=${ramesh['id']}');
    expect((ledger['items'] as List).length, 2, reason: 'both entries kept');

    step('money UI: attendance');
    await t.tap(find.byTooltip('Back'));
    await pumpUntil(t, find.text('Attendance'));
    await settle(t);
    await t.tap(find.text('Attendance'));
    await pumpUntil(t, find.byKey(Key('att-Ramesh $run-present')));
    await settle(t);
    await t.tap(find.byKey(Key('att-Ramesh $run-present')));
    await settle(t);
    await t.tap(find.byKey(const Key('att-save')));
    await pumpUntil(t, find.text('Attendance saved'));
    final (_, att) = await a.call('GET', '/v1/attendance?filter[person_id]=${ramesh['id']}');
    expect(((att['items'] as List).single as Map)['status'], 'present');

    // ===== M6: harvest lot (UI) → trace shows the spray → sale (UI) → sale-line trace (API)
    step('API second plot with a no-PHI spray');
    final (_, east) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'East $run'});
    final (_, p2) = await a.call('POST', '/v1/plots', {'field_id': east['id'], 'name': 'P2'});
    final (_, cat0) = await a.call('POST', '/v1/catalog', {
      'kind': 'pesticide',
      'name': 'E2E-nophi $run',
      'attrs': {'phi_days': 0, 'rei_hours': 4},
    });
    final (_, spray2) = await a.call('POST', '/v1/activities', {
      'plot_id': p2['id'],
      'type': typeId('spray'),
      'title': 'East spray $run',
      'chem': {'product_id': cat0['id']},
    });
    final (stS, _) = await a.call('PATCH', '/v1/activities/${spray2['id']}', {
      'status': 'done',
      'version': spray2['version'],
      'chem': {'product_id': cat0['id'], 'ppe_confirmed': true},
    });
    expect(stS, 200);

    step('harvest UI: record a lot');
    await t.tap(find.text('Settings').last);
    await settle(t);
    // The Settings branch keeps its last sub-page (Stock): go back to the list.
    if (find.byTooltip('Back').evaluate().isNotEmpty) await t.tap(find.byTooltip('Back').last);
    await revealMore(t, 'more-harvest');
    await settle(t);
    await t.tap(find.byKey(const Key('more-harvest')));
    await pumpUntil(t, find.byKey(const Key('harvest-record')));
    await settle(t);
    await noSnackBar(t);
    for (var i = 0; i < 3 && find.byKey(const Key('lot-place')).evaluate().isEmpty; i++) {
      await t.tap(find.byKey(const Key('harvest-record')));
      await t.pump(const Duration(seconds: 2));
      await settle(t);
    }
    await pumpUntil(t, find.byKey(const Key('lot-place')));
    await t.pump(const Duration(seconds: 2));
    await settle(t);
    await t.tap(find.byKey(const Key('lot-place')));
    await pumpUntil(t, find.textContaining('East $run › P2'));
    await t.tap(find.textContaining('East $run › P2').last);
    await settle(t);
    await typeInto(t, find.byKey(const Key('lot-qty')), '50');
    await t.tap(find.byKey(const Key('lot-save')));
    final (_, lots) = await () async {
      for (var i = 0; i < 50; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final r = await a.call('GET', '/v1/lots');
        if ((r.$2['items'] as List).isNotEmpty) return r;
      }
      throw TestFailure('lot not created');
    }();
    final lot = (lots['items'] as List).single as Map;
    expect(lot['qty_left'], 50);
    await pumpUntil(t, find.byKey(Key('lot-${lot['code']}')));

    step('scan UI: the label code opens the lot (typed: no label in front of the emulator camera)');
    await t.tap(find.byKey(const Key('harvest-scan')));
    await pumpUntil(t, find.byKey(const Key('lot-scan-code')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('lot-scan-code')), '${lot['code']}');
    await t.tap(find.byKey(const Key('lot-scan-go')));

    step('trace UI shows the spray');
    await pumpUntil(t, find.byKey(const Key('trace-list')));
    await pumpUntil(t, find.textContaining('P2'));
    await t.scrollUntilVisible(
      find.byKey(Key('trace-chem-${spray2['id']}')),
      150,
      scrollable: find.descendant(of: find.byKey(const Key('trace-list')), matching: find.byType(Scrollable)),
    );
    expect(find.textContaining('E2E-phi $run'), findsNothing, reason: 'P1 spray is on another field');

    step('lot label UI: QR label with a Print button');
    await t.tap(find.byKey(const Key('lot-actions')));
    await settle(t);
    await t.tap(find.text('Label').last);
    await pumpUntil(t, find.byKey(const Key('lot-label-print')));
    expect(find.byKey(const Key('lot-qr')), findsOneWidget);
    await t.tap(find.text('Close').last); // the system print dialog itself is outside the app
    await settle(t);

    step('sales UI: sell 20 from the lot');
    await settle(t); // the lot page's route transition can still show two Back buttons
    await t.tap(find.byTooltip('Back').last);
    await pumpUntil(t, find.text('Sales'));
    await settle(t);
    await t.tap(find.text('Sales'));
    await pumpUntil(t, find.byKey(const Key('harvest-new-sale')));
    await settle(t);
    await noSnackBar(t);
    await t.tap(find.byKey(const Key('harvest-new-sale')));
    await pumpUntil(t, find.byKey(const Key('sale-qty')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('sale-qty')), '20');
    await typeInto(t, find.byKey(const Key('sale-price')), '30');
    await t.tap(find.byKey(const Key('sale-save')));
    await pumpUntil(t, find.textContaining('${lot['code']} 20'));
    final (_, lotAfter) = await a.call('GET', '/v1/lots/${lot['id']}');
    expect(lotAfter['qty_left'], 30);
    expect(lotAfter['status'], 'part_sold');

    step('API sale-line trace');
    final (_, sales) = await a.call('GET', '/v1/sales');
    final sale = (sales['items'] as List).single as Map;
    expect(sale['total'], 600);
    final line = (sale['lines'] as List).single as Map;
    final (stT, tr) = await a.call('GET', '/v1/sale-lines/${line['id']}/trace');
    expect(stT, 200, reason: '$tr');
    expect((tr['sources'] as List).map((s) => (s as Map)['plot_id']), contains(p2['id']));
    expect((tr['chemicals'] as List).map((c) => (c as Map)['activity_id']), [spray2['id']]);

    // ===== M7: machine (UI) → hours reading (UI) opens a service task → breakdown (UI) → weather (UI)
    Future<void> openMachines() async {
      await t.tap(find.text('Settings').last);
      await settle(t);
      while (find.byTooltip('Back').evaluate().isNotEmpty) {
        await t.tap(find.byTooltip('Back').last);
        await settle(t);
      }
      await pumpUntil(t, find.byKey(const Key('more-assets')));
      await t.ensureVisible(find.byKey(const Key('more-assets')));
      await settle(t);
      await t.tap(find.byKey(const Key('more-assets')));
      await pumpUntil(t, find.byKey(const Key('assets-add')));
      await settle(t);
      await noSnackBar(t);
    }

    step('machines UI: add a tractor');
    await openMachines();
    await t.tap(find.byKey(const Key('assets-add')));
    await pumpUntil(t, find.byKey(const Key('asset-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('asset-name')), 'Tractor $run');
    await typeInto(t, find.byKey(const Key('asset-hours')), '240');
    await t.tap(find.byKey(const Key('assets-save')));
    await pumpUntil(t, find.byKey(Key('asset-Tractor $run')));
    final (_, assetList) = await a.call('GET', '/v1/assets');
    final tractor = (assetList['items'] as List).single as Map;
    expect(tractor['hour_meter'], 240);
    expect(tractor['farm_id'], isNotNull);

    step('API oil-change plan + hours meter');
    final (stP, plan) = await a.call('POST', '/v1/maintenance-plans', {
      'asset_id': tractor['id'],
      'name': 'Oil change',
      'every_hours': 250,
      'lead_hours': 5,
    });
    expect(stP, 201, reason: '$plan');
    expect(plan['open_activity_id'], isNull, reason: '240 h is not due yet');
    final (stM, _) = await a.call('POST', '/v1/meters', {
      'kind': 'machine_hours',
      'name': 'Hours $run',
      'unit': 'h',
      'target_type': 'asset',
      'target_id': tractor['id'],
    });
    expect(stM, 201);

    step('meters UI: reading 248 opens a service task');
    await t.tap(find.byTooltip('Back'));
    await settle(t);
    await openMachines();
    await t.tap(find.text('Meters'));
    await pumpUntil(t, find.byKey(Key('meter-Hours $run')));
    await settle(t);
    await t.tap(find.byKey(Key('meter-reading-Hours $run'))); // the row opens the meter page; + adds a reading
    await pumpUntil(t, find.byKey(const Key('reading-value')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('reading-value')), '248');
    await t.tap(find.byKey(const Key('assets-save')));
    final taskId = await () async {
      for (var i = 0; i < 50; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final (_, p) = await a.call('GET', '/v1/maintenance-plans/${plan['id']}');
        if (p['open_activity_id'] != null) return p['open_activity_id'] as String;
      }
      throw TestFailure('no service task');
    }();
    final (_, task) = await a.call('GET', '/v1/activities/$taskId');
    expect(task['status'], 'todo');
    expect(task['title'], contains('Oil change'));
    await pumpUntil(t, find.textContaining('248 h'));

    step('machines UI: service due + report breakdown');
    await t.tap(find.byTooltip('Back'));
    await settle(t);
    await openMachines();
    await pumpUntil(t, find.text('Service due'));
    await t.tap(find.byKey(Key('asset-Tractor $run')));
    await pumpUntil(t, find.byKey(const Key('asset-breakdown')));
    await settle(t);
    await t.tap(find.byKey(const Key('asset-breakdown')));
    await pumpUntil(t, find.byKey(const Key('breakdown-desc')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('breakdown-desc')), 'Hydraulic leak');
    await t.tap(find.text('Machine has stopped'));
    await settle(t);
    await t.tap(find.text('Save').last);
    await pumpUntil(t, find.text('In repair'));
    final (_, tr2) = await a.call('GET', '/v1/assets/${tractor['id']}');
    expect(tr2['status'], 'in_repair');
    final (_, bds) = await a.call('GET', '/v1/breakdowns');
    expect(((bds['items'] as List).single as Map)['activity_id'], isNotNull, reason: 'repair task');

    step('weather UI: add today\'s rain');
    await t.tap(find.text('Weather'));
    await pumpUntil(t, find.byKey(const Key('weather-add')));
    await settle(t);
    await noSnackBar(t);
    await t.tap(find.byKey(const Key('weather-add')));
    await pumpUntil(t, find.byKey(const Key('weather-rain')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('weather-rain')), '7');
    await t.tap(find.byKey(const Key('weather-save')));
    await pumpUntil(t, find.textContaining('7 mm'));
    final (_, w) = await a.call('GET', '/v1/weather');
    final today = (w['days'] as List).first as Map;
    expect(today['source'], 'manual');
    expect(today['rain_mm'], 7);

    // ===== M8: batch with no area (API) → Insights shows cost/kg and why yield/acre is missing (UI) → low-stock
    // alert acknowledged (UI) → global search opens the field (UI)
    step('API crop batch on East (no area), lot, expense, low-stock item');
    final (_, crops) = await a.call('GET', '/v1/catalog?filter[kind]=crop&filter[status]=approved&limit=1');
    final cropId = ((crops['items'] as List).first as Map)['id'];
    final (stB, batch) = await a.call('POST', '/v1/crop-batches', {
      'farm_id': farmId,
      'crop_id': cropId,
      'name': 'Batch $run',
      'start_date': DateTime.now().subtract(const Duration(days: 30)).toIso8601String().substring(0, 10),
    });
    expect(stB, 201, reason: '$batch');
    await a.call('POST', '/v1/batch-areas', {'batch_id': batch['id'], 'field_id': east['id']});
    final (stL, _) = await a.call('POST', '/v1/lots', {
      'qty': 100,
      'unit': 'kg',
      'crop_batch_id': batch['id'],
      'sources': [
        {'plot_id': p2['id']},
      ],
    });
    expect(stL, 201);
    final (_, cats) = await a.call('GET', '/v1/ref/lookups/expense_category');
    final fuel = ((cats['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == 'fuel'))['id'];
    final (stE, _) = await a.call('POST', '/v1/expenses', {
      'date': DateTime.now().toIso8601String().substring(0, 10),
      'category': fuel,
      'amount': 1000,
      'target_type': 'crop_batch',
      'target_id': batch['id'],
    });
    expect(stE, 201);
    final (_, icats) = await a.call('GET', '/v1/ref/lookups/item_category');
    final (stI, _) = await a.call('POST', '/v1/items', {
      'name': 'Low $run',
      'category': ((icats['items'] as List).first as Map)['id'],
      'unit': 'kg',
      'min_stock': 5,
    });
    expect(stI, 201);

    step('insights UI: cost/kg and the missing-area reason');
    await t.tap(find.text('Settings').last);
    await settle(t);
    while (find.byTooltip('Back').evaluate().isNotEmpty) {
      await t.tap(find.byTooltip('Back').last);
      await settle(t);
    }
    // The More list keeps its scroll position (M7 scrolled down to Machines & water): back to the top first.
    await pumpUntil(t, find.byKey(const Key('more-assets')));
    await t.fling(find.byType(ListView).first, const Offset(0, 2000), 3000);
    await settle(t);
    await pumpUntil(t, find.byKey(const Key('more-insights')));
    await t.ensureVisible(find.byKey(const Key('more-insights')));
    await settle(t);
    await t.tap(find.byKey(const Key('more-insights')));
    await pumpUntil(t, find.byKey(const Key('insights-recompute')));
    await settle(t);
    await t.tap(find.byKey(const Key('insights-recompute')));
    await pumpUntil(t, find.textContaining('Area of Field East $run not entered'));
    final card = find.byKey(Key('batch-Batch $run'));
    expect(
      find
          .descendant(of: card, matching: find.byKey(const Key('metric-cost_per_kg')))
          .evaluate()
          .map((e) => (e.widget as Text).data),
      ['10'],
    );

    step('alerts UI: acknowledge low stock');
    await t.tap(find.text('Alerts'));
    await pumpUntil(t, find.byKey(const Key('alert-menu-stock_low')));
    await settle(t);
    expect(find.textContaining('Low $run: below minimum stock'), findsOneWidget);
    await t.tap(find.byKey(const Key('alert-menu-stock_low')));
    await settle(t);
    await t.tap(find.text('Seen').last);
    final (_, al) = await () async {
      for (var i = 0; i < 50; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final r = await a.call('GET', '/v1/alerts');
        final low = (r.$2['items'] as List).cast<Map<String, dynamic>>().where((x) => x['rule'] == 'stock_low');
        if (low.isNotEmpty && low.first['status'] == 'ack') return r;
      }
      throw TestFailure('alert not acknowledged');
    }();
    expect(al['items'], isNotEmpty);

    step('search UI: find the field');
    await t.tap(find.byKey(const Key('insights-search')));
    await settle(t);
    await t.enterText(find.byType(TextField).last, 'East $run');
    await pumpUntil(t, find.byKey(Key('search-field-East $run')));
    await t.tap(find.byKey(Key('search-field-East $run')));
    await settle(t);
    await t.pump(const Duration(seconds: 2));
    await settle(t);
    expect(find.textContaining('Page not found'), findsNothing);

    // ===== M9: cover plan Ravi → Sanjay + a task for Ravi due today (API) → mark Ravi away in the UI → the task
    // is now Sanjay's (API) and the Away list shows the cover → report an incident (UI) → removing the absence
    // gives the task back (API)
    step('API cover plan + task for Ravi due today');
    final raviId = (mem['member'] as Map)['id'] as String;
    final sanjayId = (sk['member'] as Map)['id'] as String;
    final (stCp, cp) = await a.call('POST', '/v1/cover-plans', {
      'user_id': raviId,
      'backups': [sanjayId],
      'handover_notes': 'Pump key in the store',
    });
    expect(stCp, 201, reason: '$cp');
    // due at 12:00 IST on the device's today, so the org-local day equals the day the date picker defaults to
    final now = DateTime.now();
    final (stCt, coverTask) = await a.call('POST', '/v1/activities', {
      'field_id': east['id'],
      'type': typeId('weeding'),
      'title': 'Cover $run',
      'assignee_id': raviId,
      'due_at': DateTime.utc(now.year, now.month, now.day, 6, 30).toIso8601String(),
    });
    expect(stCt, 201, reason: '$coverTask');

    step('records UI: mark Ravi away');
    await t.tap(find.text('Settings').last);
    await settle(t);
    while (find.byTooltip('Back').evaluate().isNotEmpty) {
      await t.tap(find.byTooltip('Back').last);
      await settle(t);
    }
    // the More list is lazy and keeps its scroll position: from the top, drag until the Records row is built
    await pumpUntil(t, find.byKey(const Key('more-assets')));
    await t.fling(find.byType(ListView).first, const Offset(0, 2000), 3000);
    await settle(t);
    for (var i = 0; i < 20 && find.byKey(const Key('more-records')).evaluate().isEmpty; i++) {
      await t.drag(find.byType(ListView).first, const Offset(0, -200));
      await settle(t);
    }
    await t.ensureVisible(find.byKey(const Key('more-records')));
    await settle(t);
    await t.tap(find.byKey(const Key('more-records')));
    await pumpUntil(t, find.byKey(const Key('records-away')));
    await settle(t);
    await t.tap(find.byKey(const Key('records-away')));
    await pumpUntil(t, find.byKey(const Key('away-person')));
    await settle(t);
    await t.tap(find.byKey(const Key('away-person')));
    await settle(t);
    await t.tap(find.text('Ravi').last);
    await settle(t);
    await t.tap(find.byKey(const Key('away-save')));
    await pumpUntil(t, find.text('1 task moved to Sanjay'));
    final (_, moved) = await a.call('GET', '/v1/activities/${coverTask['id']}');
    expect(moved['assignee_id'], sanjayId, reason: 'the task went to the backup');
    await pumpUntil(t, find.byKey(const Key('absence-Ravi')));
    expect(
      find.descendant(of: find.byKey(const Key('absence-Ravi')), matching: find.textContaining('Cover: Sanjay')),
      findsOneWidget,
    );

    step('records UI: report an incident');
    await noSnackBar(t);
    await t.tap(find.text('Incidents'));
    await pumpUntil(t, find.byKey(const Key('records-incident')));
    await settle(t);
    await t.tap(find.byKey(const Key('records-incident')));
    await pumpUntil(t, find.byKey(const Key('incident-desc')));
    await t.enterText(find.byKey(const Key('incident-desc')), 'Fence broken $run');
    await t.tap(find.byKey(const Key('incident-save')));
    await pumpUntil(t, find.textContaining('Fence broken $run'));
    final (_, incs) = await a.call('GET', '/v1/incidents');
    expect((incs['items'] as List).where((x) => (x as Map)['description'] == 'Fence broken $run'), hasLength(1));

    step('API removing the absence gives the task back');
    final (_, abs) = await a.call('GET', '/v1/absences?filter[user_id]=$raviId');
    final (stD, _) = await a.call('DELETE', '/v1/absences/${((abs['items'] as List).single as Map)['id']}');
    expect(stD, 204);
    final (_, back) = await a.call('GET', '/v1/activities/${coverTask['id']}');
    expect(back['assignee_id'], raviId);

    // ===== M10: admin moves the farm to a plan with sensors (API) -> add a soil sensor in the UI, read its one-time
    // token from the dialog -> the "device" posts dry soil with that token -> the API's worker opens an alert ->
    // the sensor sheet shows 9.5 % and the alert inbox shows it
    step('API admin plan with sensors');
    final admin = await Api.loginAdmin();
    final (_, orgs) = await admin.call('GET', '/v1/admin/orgs?q=$codeA');
    final orgA = (orgs['items'] as List).cast<Map<String, dynamic>>().singleWhere((o) => o['code'] == codeA);
    final (_, plans) = await admin.call('GET', '/v1/admin/plans');
    final large = (plans['items'] as List).cast<Map<String, dynamic>>().singleWhere((p) => p['code'] == 'large');
    final (stPl, pl) = await admin.call('PATCH', '/v1/admin/orgs/${orgA['id']}', {
      'plan_id': large['id'],
      'version': orgA['version'],
    });
    expect(stPl, 200, reason: '$pl');

    /// [ready] is the Key (or a Finder) that shows the page is open.
    Future<void> openMore(String key, Object ready) async {
      await t.tap(find.text('Settings').last);
      await settle(t);
      while (find.byTooltip('Back').evaluate().isNotEmpty) {
        await t.tap(find.byTooltip('Back').last);
        await settle(t);
      }
      // the More list is lazy and keeps its scroll position (M9 left it at Records): back to the top first
      await pumpUntil(t, find.byType(ListView));
      await t.fling(find.byType(ListView).first, const Offset(0, 2000), 3000);
      await settle(t);
      for (var i = 0; i < 20 && find.byKey(Key(key)).evaluate().isEmpty; i++) {
        await t.drag(find.byType(ListView).first, const Offset(0, -200));
        await settle(t);
      }
      await t.ensureVisible(find.byKey(Key(key)));
      await settle(t);
      await t.tap(find.byKey(Key(key)));
      await pumpUntil(t, ready is Finder ? ready : find.byKey(ready as Key));
      await settle(t);
      await noSnackBar(t);
    }

    step('sensors UI: add a soil sensor, token shown once');
    await openMore('more-assets', const Key('assets-add'));
    await t.ensureVisible(find.text('Sensors'));
    await settle(t);
    await t.tap(find.text('Sensors'));
    await pumpUntil(t, find.byKey(const Key('sensor-add')));
    await settle(t);
    await t.tap(find.byKey(const Key('sensor-add')));
    await pumpUntil(t, find.byKey(const Key('sensor-model')));
    await settle(t);
    await t.tap(find.byKey(const Key('sensor-model')));
    await settle(t);
    // the catalogue grew (M10b valve/pump controllers): the item may be below the menu's fold
    await t.scrollUntilVisible(
      find.textContaining('Soil moisture + temperature'),
      100,
      scrollable: find.byType(Scrollable).last,
    );
    await settle(t);
    await t.tap(find.textContaining('Soil moisture + temperature').last);
    await settle(t);
    final devEui = '70b3d5${run.toString().padLeft(10, '0')}';
    await typeInto(t, find.byKey(const Key('sensor-ext')), devEui);
    await typeInto(t, find.byKey(const Key('sensor-name')), 'Soil $run');
    await t.tap(find.byKey(const Key('sensor-save')));
    await pumpUntil(t, find.byKey(const Key('sensor-token')));
    final token = (find.byKey(const Key('sensor-token')).evaluate().single.widget as SelectableText).data!;
    expect(token, startsWith('dv_'));
    await t.tap(find.byKey(const Key('sensor-token-done')));
    await pumpUntil(t, find.byKey(Key('sensor-Soil $run')));
    final (_, devs) = await a.call('GET', '/v1/devices');
    final dev = (devs['items'] as List).cast<Map<String, dynamic>>().single;
    expect(dev['ext_id'], devEui);
    expect(dev.containsKey('token'), isFalse, reason: 'the token is never listed');

    step('device posts dry soil -> reading + alert');
    final ts = DateTime.now().toUtc();
    final (stIng, ing) = await Api.ingest(token, {
      'battery': 87,
      'readings': [
        for (var i = 2; i >= 0; i--)
          {
            'ts': ts.subtract(Duration(minutes: i)).toIso8601String(),
            'values': {'moisture_15': 9.5, 'moisture_45': 28, 'temp_15': 24.5, 'ec_15': 0.6},
          },
      ],
    });
    expect(stIng, 202, reason: '$ing');
    expect(ing['accepted'], 12, reason: '$ing');
    await () async {
      for (var i = 0; i < 75; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final (_, al) = await a.call('GET', '/v1/alerts?rule=reading_out_of_range');
        if ((al['items'] as List).isNotEmpty) return;
      }
      throw TestFailure('no reading_out_of_range alert (worker job sensors.alerts)');
    }();

    step('sensors UI: sheet shows the dry reading');
    await openMore('more-assets', const Key('assets-add'));
    await t.ensureVisible(find.text('Sensors'));
    await settle(t);
    await t.tap(find.text('Sensors'));
    await pumpUntil(t, find.byKey(Key('sensor-Soil $run')));
    await settle(t);
    expect(
      find.descendant(of: find.byKey(Key('sensor-Soil $run')), matching: find.text('Battery 87%')),
      findsOneWidget,
    );
    await t.tap(find.byKey(Key('sensor-Soil $run')));
    await pumpUntil(t, find.byKey(const Key('sensor-metric-moisture_15')));
    await settle(t);
    expect(
      find.descendant(of: find.byKey(const Key('sensor-metric-moisture_15')), matching: find.text('9.5 %')),
      findsOneWidget,
    );
    expect(find.text('Alert below 15'), findsOneWidget);
    await t.tapAt(const Offset(10, 10)); // close the sheet
    await settle(t);

    step('alerts UI: dry soil alert');
    await openMore('more-insights', const Key('insights-recompute'));
    await t.tap(find.text('Alerts'));
    await pumpUntil(t, find.textContaining('Soil $run'));
    expect(find.textContaining('9.5 %, below 15'), findsOneWidget);

    // ===== M10b: a pump controller + tank level (API) with a block interlock (tank < 50 cm) and a stop interlock
    // (tank < 30 cm). UI: start is refused while the tank is unknown; tank full -> start for 30 min -> confirm in
    // the second dialog; the "pump" pulls the command and acks; the tank runs low -> the API stops the pump by
    // itself; the sheet shows both rows (the stop with the interlock shield).
    step('API pump + tank + interlocks');
    final (_, models) = await a.call('GET', '/v1/sensor-models');
    String modelId(String code) =>
        (models['items'] as List).cast<Map<String, dynamic>>().singleWhere((m) => m['code'] == code)['id'] as String;
    final (stPu, pump) = await a.call('POST', '/v1/devices', {
      'model_id': modelId('pump_controller'),
      'ext_id': 'a84041${run.toString().padLeft(10, '0')}',
      'name': 'Pump $run',
    });
    expect(stPu, 201, reason: '$pump');
    final (stTk, tank) = await a.call('POST', '/v1/devices', {
      'model_id': modelId('tank_level_ultrasonic'),
      'ext_id': 'b84041${run.toString().padLeft(10, '0')}',
      'name': 'Tank $run',
    });
    expect(stTk, 201, reason: '$tank');
    final tankMeter = (tank['meters'] as List).cast<Map<String, dynamic>>().single['id'];
    for (final il in [
      {'name': 'Tank low', 'kind': 'block', 'op': 'below', 'value': 50},
      {'name': 'Tank empty', 'kind': 'stop', 'op': 'below', 'value': 30},
    ]) {
      final (st, out) = await a.call('POST', '/v1/interlocks', {'device_id': pump['id'], 'meter_id': tankMeter, ...il});
      expect(st, 201, reason: '$out');
    }
    final pumpTok = pump['token'] as String, tankTok = tank['token'] as String;
    Future<void> post(String tok, Map<String, num> values) async {
      final (st, out) = await Api.ingest(tok, {
        'readings': [
          {'ts': DateTime.now().toUtc().toIso8601String(), 'values': values},
        ],
      });
      expect(st, 202, reason: '$out');
    }

    final sheetList = find.descendant(of: find.byType(BottomSheet), matching: find.byType(Scrollable)).first;
    Future<void> openPumpSheet() async {
      await openMore('more-assets', const Key('assets-add'));
      await t.ensureVisible(find.text('Sensors'));
    await settle(t);
    await t.tap(find.text('Sensors'));
      await pumpUntil(t, find.byType(ListTile));
      await settle(t);
      await t.scrollUntilVisible(find.byKey(Key('sensor-Pump $run')), 200, scrollable: find.byType(Scrollable).last);
      await settle(t);
      await t.tap(find.byKey(Key('sensor-Pump $run')));
      await pumpUntil(t, find.byType(BottomSheet));
      await settle(t);
      await t.scrollUntilVisible(find.byKey(const Key('command-start')), 120, scrollable: sheetList);
      await settle(t);
    }

    Future<void> startPump() async {
      await t.tap(find.byKey(const Key('command-start')));
      await pumpUntil(t, find.byKey(const Key('command-minutes')));
      await typeInto(t, find.byKey(const Key('command-minutes')), '30');
      await t.tap(find.byKey(const Key('command-next')));
      await settle(t);
    }

    step('pump UI: start refused while the tank level is unknown');
    await openPumpSheet();
    expect(find.text('No recent reading: blocked to be safe'), findsOneWidget);
    await startPump();
    await pumpUntil(t, find.textContaining('Blocked by interlock: Tank low'));
    await t.tapAt(const Offset(10, 10));
    await settle(t);
    await noSnackBar(t);

    step('pump UI: tank full -> start for 30 min -> confirm');
    await post(tankTok, {'level': 120});
    await openPumpSheet();
    await startPump();
    await pumpUntil(t, find.byKey(const Key('command-confirm')));
    expect(find.text('Start pump for 30 min'), findsOneWidget);
    await t.tap(find.byKey(const Key('command-confirm')));
    await settle(t);
    final (_, q) = await Api.device(pumpTok, 'GET', '/v1/ingest/commands');
    final queued = (q['items'] as List).cast<Map<String, dynamic>>();
    expect(queued.map((x) => x['command']), ['start'], reason: '$q');
    expect(queued.single['payload_hex'], '01001e');
    final (stAck, ack) = await Api.device(pumpTok, 'POST', '/v1/ingest/commands/${queued.single['id']}/ack', {
      'ok': true,
    });
    expect(stAck, 204, reason: '$ack');
    await post(pumpTok, {'state': 1, 'power': 3.2});

    step('tank runs low -> automatic stop');
    await post(tankTok, {'level': 20});
    final (_, stops) = await a.call('GET', '/v1/commands?filter[device_id]=${pump['id']}&filter[source]=interlock');
    final stop = (stops['items'] as List).cast<Map<String, dynamic>>().single;
    expect(stop['command'], 'stop');
    expect(stop['interlock_name'], 'Tank empty');
    final (_, q2) = await Api.device(pumpTok, 'GET', '/v1/ingest/commands');
    expect(((q2['items'] as List).single as Map)['command'], 'stop');
    await post(pumpTok, {'state': 0, 'power': 0});

    step('pump UI: audit rows');
    await t.tapAt(const Offset(10, 10));
    await settle(t);
    await openPumpSheet();
    await t.scrollUntilVisible(find.byKey(Key('command-row-${stop['id']}')), 120, scrollable: sheetList);
    await settle(t);
    expect(
      find.descendant(of: find.byKey(Key('command-row-${stop['id']}')), matching: find.text('stop · done')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: find.byKey(Key('command-row-${stop['id']}')), matching: find.byIcon(Icons.shield_outlined)),
      findsOneWidget,
    );
    expect(find.text('start · done'), findsOneWidget);
    expect(find.text('start · blocked'), findsOneWidget);
    await t.tapAt(const Offset(10, 10));
    await settle(t);

    // ===== M10c-B9: the screens built in M10c-B2…B8, each opened on the phone, with one write checked via the API
    Future<void> goTab(String tab) async {
      while (find.byTooltip('Back').evaluate().isNotEmpty) {
        await t.tap(find.byTooltip('Back').last);
        await settle(t);
      }
      await noSnackBar(t); // a snackbar sits over the bottom bar
      FocusManager.instance.primaryFocus?.unfocus(); // and so does the keyboard left by the last form
      await t.pump(const Duration(seconds: 1));
      await settle(t);
      await t.tap(find.text(tab).last);
      await settle(t);
      // each tab keeps its own page stack: an earlier step may have left a page open there
      while (find.byTooltip('Back').evaluate().isNotEmpty) {
        await t.tap(find.byTooltip('Back').last);
        await settle(t);
      }
    }

    // the lists are lazy: scroll the page's vertical list until the row is built and on screen
    Future<void> scrollTo(Finder f) async {
      final vertical = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down);
      if (f.evaluate().isEmpty) {
        await t.scrollUntilVisible(f, 200, scrollable: vertical.last);
      }
      await t.ensureVisible(f);
      await settle(t);
    }

    Future<Map<String, dynamic>> pollApi(String path, bool Function(Map<String, dynamic>) ok, String what) async {
      for (var i = 0; i < 50; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final (_, out) = await a.call('GET', path);
        if (ok(out)) return out;
      }
      throw TestFailure('$what never reached the API ($path)');
    }

    step('team UI: members list + role editor rename');
    await openMore('more-team', const Key('team-add-member'));
    await pumpUntil(t, find.byKey(const Key('member-Ravi')));
    await t.tap(find.text('Roles').last);
    await pumpUntil(t, find.byType(ListTile));
    await settle(t);
    await scrollTo(find.byKey(const Key('role-Helper')));
    await t.tap(find.byKey(const Key('role-Helper')));
    await pumpUntil(t, find.byKey(const Key('role-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('role-name')), 'Helper $run');
    await scrollTo(find.byKey(const Key('role-save')));
    await t.tap(find.byKey(const Key('role-save')));
    await pollApi(
      '/v1/org/roles',
      (o) => (o['items'] as List).any((r) => (r as Map)['name'] == 'Helper $run'),
      'role rename',
    );

    step('notifications UI: morning summary off');
    await openMore('more-notifications', const Key('notify-digest'));
    await t.tap(find.byKey(const Key('notify-digest')));
    await pollApi('/v1/me/notifications', (o) => o['digest'] == false, 'digest off');

    step('alerts & costs UI: yield drop threshold 35 %');
    await openMore('more-alert-settings', const Key('setting-yield_drop_pct'));
    await scrollTo(find.byKey(const Key('setting-yield_drop_pct')));
    await typeInto(t, find.byKey(const Key('setting-yield_drop_pct')), '35');
    await scrollTo(find.byKey(const Key('settings-save')));
    await t.tap(find.byKey(const Key('settings-save')));
    await pollApi(
      '/v1/insights/settings',
      (o) => ((o['thresholds'] as Map?)?['yield_drop_pct'] as num?) == 35,
      'threshold',
    );

    step('money UI: add a budget');
    await goTab('Money');
    await t.ensureVisible(find.text('Budgets').last);
    await settle(t);
    await t.tap(find.text('Budgets').last);
    await pumpUntil(t, find.byKey(const Key('money-add-budget')));
    await settle(t);
    await t.tap(find.byKey(const Key('money-add-budget')));
    await pumpUntil(t, find.byKey(const Key('budget-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('budget-name')), 'Spray budget $run');
    await typeInto(t, find.byKey(const Key('budget-amount')), '25000');
    await t.ensureVisible(find.byKey(const Key('budget-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('budget-save')));
    await pollApi(
      '/v1/budgets',
      (o) => (o['items'] as List).any((b) => (b as Map)['name'] == 'Spray budget $run' && b['amount'] == 25000),
      'budget',
    );

    step('work UI: board view, task page rename');
    await goTab('Work');
    await t.pump(const Duration(seconds: 2));
    if (find.byKey(const Key('task-view')).evaluate().isEmpty) {
      debugPrint('E2E SCREEN: ${find.byType(Text).evaluate().map((e) => (e.widget as Text).data).whereType<String>().take(40).join(' | ')}');
    }
    await pumpUntil(t, find.byKey(const Key('task-view')));
    await t.tap(find.byIcon(Icons.view_kanban_outlined)); // the Board segment
    await pumpUntil(t, find.byKey(const Key('board-todo')));
    await settle(t);
    // open the task page by its route (row → page navigation is covered by widget tests; the list is long here)
    unawaited(GoRouter.of(t.element(find.byKey(const Key('task-view')))).push('/work/task/${coverTask['id']}'));
    await pumpUntil(t, find.byKey(const Key('task-title')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('task-title')), 'Cover renamed $run');
    await t.tap(find.byKey(const Key('task-save')));
    await pollApi('/v1/activities/${coverTask['id']}', (o) => o['title'] == 'Cover renamed $run', 'task rename');

    step('work UI: crop batch page');
    await goTab('Work');
    await t.tap(find.text('Crop batches').last);
    await pumpUntil(t, find.byType(ListTile));
    await settle(t);
    await scrollTo(find.byKey(Key('batch-${batch['id']}')));
    await t.tap(find.byKey(Key('batch-${batch['id']}')));
    await pumpUntil(t, find.byKey(const Key('batch-detail')));
    expect(find.byKey(const Key('batch-log-stage')), findsOneWidget);
    expect(find.textContaining('Batch $run'), findsWidgets);

    step('records UI: add a risk');
    await openMore('more-records', const Key('records-away'));
    await t.ensureVisible(find.text('Risks'));
    await settle(t);
    await t.tap(find.text('Risks'));
    await pumpUntil(t, find.byKey(const Key('records-add-risks')));
    await settle(t);
    await t.tap(find.byKey(const Key('records-add-risks')));
    await pumpUntil(t, find.byKey(const Key('risks-description')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('risks-description')), 'Pump house flooding $run');
    await t.ensureVisible(find.byKey(const Key('risks-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('risks-save')));
    await pumpUntil(t, find.text('Pump house flooding $run'));
    await pollApi(
      '/v1/risks',
      (o) => (o['items'] as List).any((r) => (r as Map)['description'] == 'Pump house flooding $run'),
      'risk',
    );

    step('machines UI: asset page with its plan');
    await openMore('more-assets', const Key('assets-add'));
    await t.tap(find.byKey(Key('asset-Tractor $run')));
    await pumpUntil(t, find.byKey(const Key('asset-open')));
    await settle(t);
    await t.tap(find.byKey(const Key('asset-open')));
    await pumpUntil(t, find.byKey(const Key('asset-edit')));
    await settle(t);
    await scrollTo(find.text('Oil change'));
    expect(find.text('Oil change'), findsWidgets);

    step('meters UI: meter page chart');
    await openMore('more-assets', const Key('assets-add'));
    await t.tap(find.text('Meters'));
    await pumpUntil(t, find.byKey(Key('meter-Hours $run')));
    await settle(t);
    await t.tap(find.byKey(Key('meter-Hours $run')));
    await pumpUntil(t, find.byKey(const Key('meter-bucket')));
    await pumpUntil(t, find.byWidgetPredicate((w) => w.key == const Key('meter-chart') || w.key == const Key('meter-no-data')));

    step('sensors UI: device page, ingest keys, vendor clouds');
    await openMore('more-assets', const Key('assets-add'));
    await t.ensureVisible(find.text('Sensors'));
    await settle(t);
    await t.tap(find.text('Sensors'));
    await pumpUntil(t, find.byKey(Key('sensor-Soil $run')));
    await settle(t);
    await t.tap(find.byKey(Key('sensor-Soil $run')));
    await pumpUntil(t, find.byKey(const Key('sensor-open')));
    await settle(t);
    await t.tap(find.byKey(const Key('sensor-open')));
    await pumpUntil(t, find.byKey(const Key('device-metric-moisture_15')));
    await settle(t);
    await t.tap(find.byTooltip('Back').last);
    await settle(t);
    await t.tap(find.byTooltip('Ingest keys'));
    await pumpUntil(t, find.byKey(const Key('key-add')));
    await settle(t);
    await t.tap(find.byTooltip('Back').last);
    await settle(t);
    await t.tap(find.byTooltip('Vendor clouds'));
    await pumpUntil(t, find.byKey(const Key('vendor-add')));
    await settle(t);

    // ===== M12-B1: livestock, animal by animal (module switch, herd, 1,200 hens in one go, selection, events)
    step('settings UI: switch livestock on');
    expect(find.byIcon(Icons.pets_outlined), findsNothing, reason: 'Animals tab hidden while the module is off');
    await openMore('more-farm-settings', const Key('settings-module-livestock'));
    await scrollTo(find.byKey(const Key('settings-module-livestock')));
    await t.tap(find.byKey(const Key('settings-module-livestock')));
    await settle(t);
    await scrollTo(find.byKey(const Key('settings-save')));
    await t.tap(find.byKey(const Key('settings-save')));
    await pumpUntil(t, find.byIcon(Icons.pets_outlined));
    await settle(t);

    Future<void> goAnimals() async {
      await goTab('Settings'); // leaves any open page; then the Animals tab (its label is also an inner tab)
      await t.tap(find.byIcon(Icons.pets_outlined));
      await pumpUntil(t, find.byKey(const Key('tab-groups')));
      await settle(t);
    }

    Future<void> pick(String field, String option) async {
      await scrollTo(find.byKey(Key(field)));
      await t.tap(find.byKey(Key(field)));
      await settle(t);
      await t.tap(find.text(option).last);
      await settle(t);
    }

    step('livestock UI: add a herd');
    final (_, farmsLs) = await a.call('GET', '/v1/farms?sort=name');
    final lsFarm = (farmsLs['items'] as List).first as Map;
    await goAnimals();
    await t.tap(find.byKey(const Key('tab-groups')));
    await pumpUntil(t, find.byKey(const Key('livestock-add-group')));
    await settle(t);
    await t.tap(find.byKey(const Key('livestock-add-group')));
    await pumpUntil(t, find.byKey(const Key('group-form-name')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('group-form-name')), 'Herd $run');
    await pick('group-form-species_id', 'Cattle');
    await pick('group-form-farm_id', '${lsFarm['name']}');
    await scrollTo(find.byKey(const Key('group-form-save')));
    await t.tap(find.byKey(const Key('group-form-save')));
    await pumpUntil(t, find.text('Herd $run'));
    final herdLs = await pollApi(
      '/v1/animal-groups?q=${Uri.encodeQueryComponent('Herd $run')}',
      (o) => (o['items'] as List).isNotEmpty,
      'herd',
    ).then((o) => (o['items'] as List).single as Map);

    step('livestock UI: add 1,200 hens in one go');
    final (_, poultryLs) = await a.call('GET', '/v1/catalog?filter[kind]=species&q=Poultry');
    final (stFlock, flockLs) = await a.call('POST', '/v1/animal-groups', {
      'farm_id': lsFarm['id'],
      'kind': 'flock',
      'name': 'Layers $run',
      'species_id': ((poultryLs['items'] as List).first as Map)['id'],
    });
    expect(stFlock, 201, reason: '$flockLs');
    unawaited(GoRouter.of(t.element(find.byKey(const Key('tab-groups')))).push('/livestock/group/${flockLs['id']}'));
    await pumpUntil(t, find.byKey(const Key('group-add-several')));
    await settle(t);
    await t.tap(find.byKey(const Key('group-add-several')));
    await pumpUntil(t, find.byKey(const Key('bulk-prefix')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('bulk-prefix')), 'H$run-');
    await typeInto(t, find.byKey(const Key('bulk-count')), '1200');
    await pumpUntil(t, find.text('Tags H$run-0001 to H$run-1200'));
    await t.tap(find.byKey(const Key('bulk-save')));
    await pollApi('/v1/animal-groups/${flockLs['id']}', (o) => o['animal_count'] == 1200, '1,200 hens');
    await pumpUntil(t, find.textContaining('H$run-0001'));
    await settle(t);
    final (_, firstHens) = await a.call('GET', '/v1/animals?filter[group_id]=${flockLs['id']}&sort=tag&limit=3');
    final henIds = [for (final h in firstHens['items'] as List) (h as Map)['id'] as String];
    expect([for (final h in firstHens['items'] as List) (h as Map)['tag']], ['H$run-0001', 'H$run-0002', 'H$run-0003']);

    step('livestock UI: select two hens, move them to the herd');
    await noSnackBar(t);
    await t.longPress(find.textContaining('H$run-0001'));
    await settle(t);
    await t.tap(find.byKey(Key('select-${henIds[1]}')));
    await settle(t);
    expect(find.text('2 selected'), findsOneWidget);
    await t.tap(find.byKey(const Key('bulk-move')));
    await pumpUntil(t, find.byKey(const Key('move-form-to_group_id')));
    await settle(t);
    await pick('move-form-to_group_id', 'Herd $run');
    await t.tap(find.byKey(const Key('move-form-save')));
    await pollApi('/v1/animal-groups/${flockLs['id']}', (o) => o['animal_count'] == 1198, 'two hens moved out');
    await pollApi('/v1/animal-groups/${herdLs['id']}', (o) => o['animal_count'] == 2, 'two hens in the herd');

    step('livestock UI: vaccinate the whole flock');
    await noSnackBar(t);
    await pumpUntil(t, find.textContaining('H$run-0003'));
    await settle(t);
    await t.longPress(find.textContaining('H$run-0003'));
    await settle(t);
    await t.tap(find.byKey(const Key('select-all')));
    await settle(t);
    expect(find.text('1198 selected'), findsOneWidget);
    await t.tap(find.byKey(const Key('bulk-record')));
    await pumpUntil(t, find.byKey(const Key('bulk-event-form-kind')));
    await settle(t);
    await pick('bulk-event-form-kind', 'Vaccination');
    await scrollTo(find.byKey(const Key('bulk-event-form-notes')));
    await typeInto(t, find.byKey(const Key('bulk-event-form-notes')), 'Ranikhet $run');
    await scrollTo(find.byKey(const Key('bulk-event-form-save')));
    await t.tap(find.byKey(const Key('bulk-event-form-save')));
    await pollApi(
      '/v1/animal-events?filter[animal_id]=${henIds[2]}&filter[kind]=vaccination',
      (o) => (o['items'] as List).isNotEmpty,
      'vaccinations',
    );
    final (_, v3) = await a.call('GET', '/v1/animal-events?filter[animal_id]=${henIds[2]}&filter[kind]=vaccination');
    expect((v3['items'] as List).length, 1, reason: 'every hen still in the flock got one');
    final (_, v1) = await a.call('GET', '/v1/animal-events?filter[animal_id]=${henIds[0]}&filter[kind]=vaccination');
    expect(v1['items'], isEmpty, reason: 'the hens moved to the herd were not in the selection');

    step('livestock UI: weigh a hen, edit the weighing, delete it');
    final henId = henIds[2];
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/animal/$henId'));
    await pumpUntil(t, find.byKey(const Key('animal-record')));
    await settle(t);
    await noSnackBar(t); // "1198 animals updated" sits over the Record button
    await t.tap(find.byKey(const Key('animal-record')));
    await pumpUntil(t, find.byKey(const Key('event-form-kind')));
    await settle(t);
    await pick('event-form-kind', 'Weight');
    await typeInto(t, find.byKey(const Key('event-form-weight_kg')), '2.1');
    await scrollTo(find.byKey(const Key('event-form-save')));
    await t.tap(find.byKey(const Key('event-form-save')));
    await pollApi('/v1/animals/$henId', (o) => o['last_weight_kg'] == 2.1, 'weight 2.1');
    final (_, wEvents) = await a.call('GET', '/v1/animal-events?filter[animal_id]=$henId&filter[kind]=weight');
    final weighing = (wEvents['items'] as List).single as Map;
    await settle(t); // the history sits below the numbers and buttons (M12-B5): scroll to the new row
    await scrollTo(find.byKey(Key('event-${weighing['id']}')));
    await t.tap(find.byKey(Key('event-${weighing['id']}')));
    await pumpUntil(t, find.byKey(const Key('event-edit-weight_kg')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('event-edit-weight_kg')), '2.3');
    await t.tap(find.byKey(const Key('event-edit-save')));
    await pollApi('/v1/animals/$henId', (o) => o['last_weight_kg'] == 2.3, 'edited weight 2.3');
    await noSnackBar(t);
    await scrollTo(find.byKey(Key('event-${weighing['id']}')));
    await t.tap(find.byKey(Key('event-${weighing['id']}')));
    await pumpUntil(t, find.byKey(const Key('event-edit-delete')));
    await settle(t);
    await scrollTo(find.byKey(const Key('event-edit-delete')));
    await t.tap(find.byKey(const Key('event-edit-delete')));
    await pumpUntil(t, find.byKey(const Key('event-edit-delete-yes')));
    await t.tap(find.byKey(const Key('event-edit-delete-yes')));
    await pollApi('/v1/animals/$henId', (o) => o['last_weight_kg'] == null, 'weighing deleted: no weight again');

    step('livestock UI: the hen is sold');
    await noSnackBar(t);
    await scrollTo(find.byKey(const Key('animal-exit')));
    await t.tap(find.byKey(const Key('animal-exit')));
    await pumpUntil(t, find.byKey(const Key('exit-form-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('exit-form-save')));
    await pollApi('/v1/animals/$henId', (o) => o['status'] == 'sold' && o['exit_on'] != null, 'sold');

    // ---- M12-B2 health & breeding
    step('livestock UI: treat a cow with a 3-day milk withdrawal (drug from stock)');
    final (_, cattleLs) = await a.call('GET', '/v1/catalog?filter[kind]=species&q=Cattle');
    final (_, catVet) = await a.call('GET', '/v1/ref/lookups/item_category');
    final vetCat = (catVet['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'vet_medicine');
    final (stDrug, drugLs) = await a.call('POST', '/v1/items', {
      'name': 'Oxytet $run',
      'category': vetCat['id'],
      'unit': 'ml',
      'milk_withdrawal_days': 3,
      'meat_withdrawal_days': 21,
    });
    expect(stDrug, 201, reason: '$drugLs');
    expect((await a.call('POST', '/v1/stock-moves', {'item_id': drugLs['id'], 'kind': 'purchase_in', 'qty': 100})).$1, 201);
    final (stCow, cowLs) = await a.call('POST', '/v1/animals', {
      'group_id': herdLs['id'],
      'species_id': ((cattleLs['items'] as List).first as Map)['id'],
      'tag': 'COW$run',
      'sex': 'f',
    });
    expect(stCow, 201, reason: '$cowLs');
    final cowId = cowLs['id'] as String;
    await noSnackBar(t);
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/animal/$cowId'));
    await pumpUntil(t, find.byKey(const Key('animal-health')));
    await settle(t);
    await t.tap(find.byKey(const Key('animal-health')));
    await pumpUntil(t, find.byKey(const Key('health-form-item_id')));
    await settle(t);
    await pick('health-form-item_id', 'Oxytet $run (ml)');
    await scrollTo(find.byKey(const Key('health-form-qty')));
    await typeInto(t, find.byKey(const Key('health-form-qty')), '10');
    await scrollTo(find.byKey(const Key('health-form-save')));
    await t.tap(find.byKey(const Key('health-form-save')));
    final treatEv = await pollApi(
      '/v1/animal-events?filter[animal_id]=$cowId&filter[kind]=treatment',
      (o) => (o['items'] as List).isNotEmpty,
      'treatment',
    ).then((o) => (o['items'] as List).single as Map);
    final cowNow = await pollApi('/v1/animals/$cowId', (o) => o['milk_withheld'] != null, 'milk withheld');
    expect(cowNow['milk_withheld'], treatEv['withdrawal_milk_until']);
    expect(DateTime.parse('${treatEv['withdrawal_milk_until']}').difference(DateTime.parse('${treatEv['date']}')).inDays, 3);
    expect((await a.call('GET', '/v1/items/${drugLs['id']}')).$2['balance'], 90, reason: '10 ml issued');
    await pumpUntil(t, find.byKey(const Key('withheld-milk_withheld')));

    step('livestock UI: service, pregnancy check, birth creates the calf with its dam');
    Future<void> breed(String kind, String prefix) async {
      await noSnackBar(t);
      await scrollTo(find.byKey(const Key('animal-breeding')));
      await t.tap(find.byKey(const Key('animal-breeding')));
      await pumpUntil(t, find.byKey(Key('breed-$kind')));
      await settle(t);
      await t.tap(find.byKey(Key('breed-$kind')));
      await pumpUntil(t, find.byKey(Key('$prefix-date')));
      await settle(t);
    }

    await breed('service', 'service-form');
    await scrollTo(find.byKey(const Key('service-form-sire_text')));
    await typeInto(t, find.byKey(const Key('service-form-sire_text')), 'HF-778');
    await scrollTo(find.byKey(const Key('service-form-save')));
    await t.tap(find.byKey(const Key('service-form-save')));
    await pollApi(
      '/v1/animal-events?filter[animal_id]=$cowId&filter[kind]=service',
      (o) => (o['items'] as List).isNotEmpty && ((o['items'] as List).first as Map)['expected_on'] != null,
      'service with expected birth',
    );
    await breed('pregnancy_check', 'pc-form');
    await scrollTo(find.byKey(const Key('pc-form-save')));
    await t.tap(find.byKey(const Key('pc-form-save')));
    await pollApi('/v1/animals/$cowId', (o) => o['status'] == 'pregnant' && o['expected_birth_on'] != null, 'pregnant');
    await breed('birth', 'birth-form');
    await scrollTo(find.byKey(const Key('birth-form-tag1')));
    await typeInto(t, find.byKey(const Key('birth-form-tag1')), 'CALF$run');
    await scrollTo(find.byKey(const Key('birth-form-save')));
    await t.tap(find.byKey(const Key('birth-form-save')));
    final calfLs = await pollApi(
      '/v1/animals?q=CALF$run',
      (o) => (o['items'] as List).isNotEmpty,
      'calf created',
    ).then((o) => (o['items'] as List).single as Map);
    expect(calfLs['dam_id'], cowId);
    expect(calfLs['sire_text'], 'HF-778');
    expect(calfLs['group_id'], herdLs['id']);
    await pollApi('/v1/animals/$cowId', (o) => o['status'] == 'active' && o['expected_birth_on'] == null, 'calved');

    step('livestock UI: selling the cow inside the meat withdrawal asks for a reason');
    await noSnackBar(t);
    await scrollTo(find.byKey(const Key('animal-exit')));
    await t.tap(find.byKey(const Key('animal-exit')));
    await pumpUntil(t, find.byKey(const Key('exit-form-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('exit-form-save')));
    await pumpUntil(t, find.byKey(const Key('withdrawal-reason')));
    await typeInto(t, find.byKey(const Key('withdrawal-reason')), 'Vet advised, not for food $run');
    await t.tap(find.byKey(const Key('withdrawal-reason-save')));
    await pollApi(
      '/v1/animals/$cowId',
      (o) => o['status'] == 'sold' && o['withdrawal_override'] == 'Vet advised, not for food $run',
      'sold with a reason',
    );

    step('livestock UI: Due tab lists an overdue vaccination');
    final (stVac, vacLs) = await a.call('POST', '/v1/animal-events', {
      'animal_id': calfLs['id'],
      'kind': 'vaccination',
      'date': '2026-01-01',
      'next_due_on': '2026-01-02',
    });
    expect(stVac, 201, reason: '$vacLs');
    await goAnimals();
    await t.ensureVisible(find.byKey(const Key('tab-due')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('tab-due')));
    await pumpUntil(t, find.byKey(Key('due-${vacLs['id']}')));

    // ===== M12-B3: production and selling animals through sales
    step('livestock UI: milking session; the treated cow is withheld and kept out of the day\'s lot');
    final cattleId = ((cattleLs['items'] as List).first as Map)['id'];
    final (_, milkA) = await a.call('POST', '/v1/animals', {
      'group_id': herdLs['id'], 'species_id': cattleId, 'tag': 'MA$run', 'sex': 'f'});
    final (_, milkB) = await a.call('POST', '/v1/animals', {
      'group_id': herdLs['id'], 'species_id': cattleId, 'tag': 'MB$run', 'sex': 'f'});
    expect((await a.call('POST', '/v1/animal-events', {
      'animal_id': milkB['id'], 'kind': 'treatment', 'measures': {'milk_withdrawal_days': 3}})).$1, 201);
    await noSnackBar(t);
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/group/${herdLs['id']}/session'));
    await pumpUntil(t, find.byKey(const Key('session-am')));
    await settle(t);
    await t.tap(find.byKey(const Key('session-am')));
    await pumpUntil(t, find.byKey(Key('qty-${milkA['id']}')));
    await settle(t);
    await scrollTo(find.byKey(Key('qty-${milkA['id']}')));
    await typeInto(t, find.byKey(Key('qty-${milkA['id']}')), '9.5');
    await scrollTo(find.byKey(Key('qty-${milkB['id']}')));
    await typeInto(t, find.byKey(Key('qty-${milkB['id']}')), '6');
    await t.tap(find.byKey(const Key('session-save')));
    // the screen closes itself once saved: wait, so the next push is not the route it pops
    for (var i = 0; i < 100 && find.byKey(const Key('session-save')).evaluate().isNotEmpty; i++) {
      await t.pump(const Duration(milliseconds: 200));
    }
    expect(find.byKey(const Key('session-save')), findsNothing);
    final milkLot = await pollApi(
      '/v1/lots?filter[product]=milk&filter[animal_group_id]=${herdLs['id']}',
      (o) => (o['items'] as List).isNotEmpty,
      'daily milk lot',
    ).then((o) => (o['items'] as List).single as Map);
    expect(milkLot['qty'], 9.5, reason: 'MB$run is in withdrawal: her 6 l are withheld');
    final (_, recsB) = await a.call('GET', '/v1/production-records?filter[animal_id]=${milkB['id']}');
    expect(((recsB['items'] as List).single as Map)['withheld'], true);
    // the Outbox replaying the same session records nothing twice
    final (_, recsA) = await a.call('GET', '/v1/production-records?filter[animal_id]=${milkA['id']}');
    final recA = (recsA['items'] as List).single as Map;
    final (stReplay, replay) = await a.call('POST', '/v1/production-bulk', {
      'date': recA['date'], 'session': 'am', 'product': 'milk', 'unit': 'l',
      'rows': [{'animal_id': milkA['id'], 'qty': 9.5}, {'animal_id': milkB['id'], 'qty': 6}]});
    expect(stReplay, 200, reason: '$replay');
    expect(replay['unchanged'], 2);
    // the day's lot sells through the usual sales
    final (stMilkSale, milkSale) = await a.call('POST', '/v1/sales', {
      'lines': [{'lot_id': milkLot['id'], 'qty': 9.5, 'price': 40}]});
    expect(stMilkSale, 201, reason: '$milkSale');
    expect((await a.call('GET', '/v1/lots/${milkLot['id']}')).$2['status'], 'sold');

    step('livestock UI: sell a cow from the group through sales');
    await noSnackBar(t);
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/group/${herdLs['id']}'));
    await pumpUntil(t, find.textContaining('MA$run'));
    await settle(t);
    await scrollTo(find.textContaining('MA$run'));
    FocusManager.instance.primaryFocus?.unfocus(); // the session screen's keyboard would cover the selection bar
    await settle(t);
    await t.longPress(find.textContaining('MA$run'));
    await pumpUntil(t, find.byKey(const Key('bulk-sell')));
    await settle(t);
    expect(find.byKey(const Key('bulk-sell')).hitTestable(), findsOneWidget);
    await t.tap(find.byKey(const Key('bulk-sell')));
    await pumpUntil(t, find.byKey(const Key('sell-form-price')));
    await settle(t);
    await scrollTo(find.byKey(const Key('sell-form-price')));
    await typeInto(t, find.byKey(const Key('sell-form-price')), '52000');
    await scrollTo(find.byKey(const Key('sell-form-save')));
    await t.tap(find.byKey(const Key('sell-form-save')));
    final soldA = await pollApi('/v1/animals/${milkA['id']}', (o) => o['status'] == 'sold' && o['exit_sale_id'] != null, 'cow sold');
    expect((await a.call('GET', '/v1/sales/${soldA['exit_sale_id']}')).$2['total'], 52000);

    // ===== M12-B4: feed, fodder & grazing
    step('livestock UI: give feed on the herd\'s Feed tab: issued from stock, feed cost per litre');
    final feedCat = (catVet['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'feed');
    final (stFeed, feedLs) = await a.call('POST', '/v1/items', {'name': 'Dairy feed $run', 'category': feedCat['id'], 'unit': 'kg'});
    expect(stFeed, 201, reason: '$feedLs');
    expect((await a.call('POST', '/v1/stock-moves',
        {'item_id': feedLs['id'], 'kind': 'purchase_in', 'qty': 100, 'unit_cost': 30})).$1, 201);
    await noSnackBar(t);
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/group/${herdLs['id']}'));
    await pumpUntil(t, find.byKey(const Key('group-tab-feed')));
    await settle(t);
    await t.ensureVisible(find.byKey(const Key('group-tab-feed')));
    await settle(t);
    await t.tap(find.byKey(const Key('group-tab-feed')));
    await pumpUntil(t, find.byKey(const Key('group-feed')));
    await settle(t);
    await t.tap(find.byKey(const Key('group-feed')));
    await pumpUntil(t, find.byKey(const Key('feed-form-item_1')));
    await settle(t);
    await pick('feed-form-item_1', 'Dairy feed $run (kg)');
    await scrollTo(find.byKey(const Key('feed-form-qty_1')));
    await typeInto(t, find.byKey(const Key('feed-form-qty_1')), '10');
    await scrollTo(find.byKey(const Key('feed-form-save')));
    await t.tap(find.byKey(const Key('feed-form-save')));
    await pollApi('/v1/items/${feedLs['id']}', (o) => o['balance'] == 90, '10 kg feed issued');
    final feedM = await pollApi('/v1/insights/animal-groups/${herdLs['id']}', (o) => true, 'feed metrics');
    final perL = (feedM['metrics'] as List).cast<Map<String, dynamic>>().firstWhere((m) => m['key'] == 'feed_cost_per_litre');
    expect(perL['value'], isNotNull, reason: '300 of feed over the herd\'s milk: $perL');
    await pumpUntil(t, find.byKey(const Key('metric-feed_cost_per_litre')));
    expect(find.descendant(of: find.byKey(const Key('metric-feed_cost_per_litre')), matching: find.text('—')), findsNothing);

    step('livestock UI: move the herd to a pasture; the Pastures tab shows it grazed');
    final (_, ftypes) = await a.call('GET', '/v1/ref/lookups/feature_type');
    final pastureType = (ftypes['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'pasture');
    final (stPast, pastLs) = await a.call('POST', '/v1/features',
        {'farm_id': herdLs['farm_id'], 'type': pastureType['id'], 'name': 'Pasture $run'});
    expect(stPast, 201, reason: '$pastLs');
    await scrollTo(find.byKey(const Key('group-graze')));
    await t.tap(find.byKey(const Key('group-graze')));
    await pumpUntil(t, find.byKey(const Key('graze-form-place')));
    await settle(t);
    await pick('graze-form-place', 'Pasture $run');
    await scrollTo(find.byKey(const Key('graze-form-save')));
    await t.tap(find.byKey(const Key('graze-form-save')));
    final moves = await pollApi('/v1/grazing-moves?filter[group_id]=${herdLs['id']}&filter[open]=true',
        (o) => (o['items'] as List).isNotEmpty, 'herd on the pasture');
    expect(((moves['items'] as List).single as Map)['feature_id'], pastLs['id']);
    await goAnimals();
    await t.ensureVisible(find.byKey(const Key('tab-pastures')));
    await settle(t);
    await t.tap(find.byKey(const Key('tab-pastures')));
    await pumpUntil(t, find.byKey(Key('pasture-${pastLs['id']}')));
    expect(find.descendant(of: find.byKey(Key('pasture-${pastLs['id']}')), matching: find.textContaining('Herd $run')),
        findsOneWidget);

    // ===== M12-B6: the last livestock forms without a device step: a daily ration, taking the herd off the pasture.
    step('livestock UI: add a daily ration and take the herd off the pasture');
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/group/${herdLs['id']}'));
    await pumpUntil(t, find.byKey(const Key('group-tab-feed')));
    await settle(t);
    await t.ensureVisible(find.byKey(const Key('group-tab-feed')));
    await settle(t);
    await t.tap(find.byKey(const Key('group-tab-feed')));
    await pumpUntil(t, find.byKey(const Key('group-ration')));
    await settle(t);
    await t.tap(find.byKey(const Key('group-ration')));
    await pumpUntil(t, find.byKey(const Key('ration-form-title')));
    await settle(t);
    await typeInto(t, find.byKey(const Key('ration-form-title')), 'Ration $run');
    await pick('ration-form-item_1', 'Dairy feed $run (kg)');
    await scrollTo(find.byKey(const Key('ration-form-qty_1')));
    await typeInto(t, find.byKey(const Key('ration-form-qty_1')), '2');
    await scrollTo(find.byKey(const Key('ration-form-save')));
    await t.tap(find.byKey(const Key('ration-form-save')));
    final rations = await pollApi('/v1/schedules?limit=200',
        (o) => (o['items'] as List).any((x) => x['title'] == 'Ration $run'), 'ration saved');
    final ration = (rations['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['title'] == 'Ration $run');
    expect(ration['animal_group_id'], herdLs['id']);
    await settle(t);
    await scrollTo(find.byKey(Key('ration-${ration['id']}'))); // the Feed tab is a lazy list: below the fold on a phone
    final feedList = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).last;
    await t.drag(feedList, const Offset(0, 3000)); // back up: grazing sits above the rations
    await settle(t);
    final openMove = ((moves['items'] as List).single as Map)['id'];
    await scrollTo(find.byKey(Key('graze-out-$openMove')));
    await t.tap(find.byKey(Key('graze-out-$openMove')));
    await pollApi('/v1/grazing-moves?filter[group_id]=${herdLs['id']}&filter[open]=true',
        (o) => (o['items'] as List).isEmpty, 'herd taken off the pasture');

    // ===== M12-B5: a collar on a cow (UI), a calm baseline and a heat spike through ingest, the worker's
    // sensors.alerts job opens collar_heat, and the alert opens her page with her numbers.
    step('livestock UI: put a collar on a cow; her numbers card shows');
    final (stHc, heatCow) = await a.call('POST', '/v1/animals', {
      'group_id': herdLs['id'],
      'species_id': ((cattleLs['items'] as List).first as Map)['id'],
      'tag': 'HEAT$run',
      'sex': 'f',
    });
    expect(stHc, 201, reason: '$heatCow');
    final (stCol, collar) = await a.call('POST', '/v1/devices', {
      'model_id': modelId('livestock_collar'),
      'ext_id': 'c84041${run.toString().padLeft(10, '0')}',
      'name': 'Collar $run',
    });
    expect(stCol, 201, reason: '$collar');
    await noSnackBar(t);
    unawaited(GoRouter.of(t.element(find.byType(Scaffold).last)).push('/livestock/animal/${heatCow['id']}'));
    await pumpUntil(t, find.byKey(const Key('animal-sensor')));
    await settle(t);
    await scrollTo(find.byKey(const Key('animal-sensor')));
    await t.tap(find.byKey(const Key('animal-sensor')));
    await pumpUntil(t, find.byKey(Key('attach-${collar['id']}')));
    await settle(t);
    await t.tap(find.byKey(Key('attach-${collar['id']}')));
    await pollApi('/v1/devices/${collar['id']}', (o) => o['target_id'] == heatCow['id'], 'collar on the cow');
    await scrollTo(find.byKey(const Key('animal-numbers')));
    expect(find.byKey(const Key('number-milk_per_day')), findsOneWidget);

    step('livestock: collar baseline then a heat spike -> collar_heat alert opens the cow');
    final collarTok = collar['token'] as String;
    final nowUtc = DateTime.now().toUtc();
    final (stBase, base) = await Api.ingest(collarTok, {
      'readings': [
        for (var i = 0; i < 30; i++)
          {
            'ts': nowUtc.subtract(Duration(hours: 3, minutes: i)).toIso8601String(),
            'values': {'activity': 300, 'rumination': 30},
          },
      ],
    });
    expect(stBase, 202, reason: '$base');
    final (stSpike, spike) = await Api.ingest(collarTok, {
      'readings': [
        for (var i = 0; i < 3; i++)
          {
            'ts': nowUtc.subtract(Duration(minutes: i)).toIso8601String(),
            'values': {'activity': 720, 'rumination': 29},
          },
      ],
    });
    expect(stSpike, 202, reason: '$spike');
    await () async {
      for (var i = 0; i < 75; i++) {
        await t.pump(const Duration(milliseconds: 200));
        final (_, al) = await a.call('GET', '/v1/alerts?rule=collar_heat');
        if ((al['items'] as List).isNotEmpty) return;
      }
      throw TestFailure('no collar_heat alert (worker job sensors.alerts)');
    }();
    await openMore('more-insights', const Key('insights-recompute'));
    await t.tap(find.text('Alerts'));
    await pumpUntil(t, find.textContaining('HEAT$run: activity up 140%'));
    await settle(t);
    await t.tap(find.textContaining('HEAT$run: activity up 140%'));
    await pumpUntil(t, find.byKey(const Key('animal-sensor')));
    expect(find.text('HEAT$run'), findsWidgets, reason: 'the alert opened her page');

    step('settings UI: switch livestock off again: tab hidden, nothing lost');
    await openMore('more-farm-settings', const Key('settings-module-livestock'));
    await scrollTo(find.byKey(const Key('settings-module-livestock')));
    await t.tap(find.byKey(const Key('settings-module-livestock')));
    await settle(t);
    await scrollTo(find.byKey(const Key('settings-save')));
    await t.tap(find.byKey(const Key('settings-save')));
    for (var i = 0; i < 100 && find.byIcon(Icons.pets_outlined).evaluate().isNotEmpty; i++) {
      await t.pump(const Duration(milliseconds: 200));
    }
    expect(find.byIcon(Icons.pets_outlined), findsNothing, reason: 'Animals tab hidden again');
    final (stOff, _) = await a.call('GET', '/v1/animals');
    expect(stOff, 404, reason: 'module off: the API refuses too');
    final (_, orgLs) = await a.call('GET', '/v1/org');
    final (stOn, _) = await a.call('PATCH', '/v1/org/settings', {'modules_on': ['livestock'], 'version': orgLs['version']});
    expect(stOn, 200);
    expect((await a.call('GET', '/v1/animal-groups/${flockLs['id']}')).$2['animal_count'], 1197, reason: 'rows kept');

    // The e2e API runs without ANTHROPIC_API_KEY (no live Claude calls here): the page says so instead of a chat.
    step('ask UI: server without a Claude key says so');
    await openMore('more-ask', find.text('Ask your farm is not set up on this server.'));
    expect(find.byKey(const Key('ask-input')), findsNothing);
    await goTab('Today');

    // ===== M13-B1: the books. Every money record of this run is already posted; the owner reads the trial balance,
    // writes a manual journal, closes the year and sees a back-dated expense refused, then reopens it.
    step('books UI: trial balance of everything this run did is balanced');
    await goTab('Money');
    await pumpUntil(t, find.byKey(const Key('money-books')));
    await t.tap(find.byKey(const Key('money-books')));
    await pumpUntil(t, find.byKey(const Key('books-difference')));
    expect(find.descendant(of: find.byKey(const Key('books-difference')), matching: find.text('Balanced')), findsOneWidget);
    final (_, tbApi) = await a.call('GET', '/v1/ledger/reports/trial-balance');
    expect((tbApi['rows'] as List).length, greaterThan(5), reason: 'purchases, sales, wages, expenses all posted');
    expect(tbApi['difference'], 0);

    step('books UI: a manual journal (owner puts money in the bank)');
    await t.tap(find.byKey(const Key('books-tab-journal')));
    await pumpUntil(t, find.byKey(const Key('books-add-journal')));
    await t.tap(find.byKey(const Key('books-add-journal')));
    await pumpUntil(t, find.byKey(const Key('journal-narration')));
    await t.enterText(find.byKey(const Key('journal-narration')), 'Owner money in $run');
    Future<void> pickAccount(int i, String label) async {
      await t.tap(find.byKey(Key('journal-account-$i')));
      await settle(t);
      await t.tap(find.text(label).last);
      await settle(t);
    }
    await pickAccount(0, '1110 · Bank and UPI');
    await t.enterText(find.byKey(const Key('journal-debit-0')), '2500');
    await pickAccount(1, "3100 · Owner's capital");
    await t.enterText(find.byKey(const Key('journal-credit-1')), '2500');
    await settle(t);
    expect(find.descendant(of: find.byKey(const Key('journal-balance')), matching: find.text('Balanced')), findsOneWidget);
    await t.tap(find.byKey(const Key('journal-save')));
    await pollApi('/v1/ledger/journals?filter[source_entity]=journal',
        (o) => (o['items'] as List).any((j) => j['narration'] == 'Owner money in $run' && j['status'] == 'posted'),
        'manual journal posted');
    await pumpUntil(t, find.text('Owner money in $run'));

    step('books UI: close the financial year; a back-dated expense is refused; reopen');
    await t.tap(find.byKey(const Key('books-tab-periods')));
    await pumpUntil(t, find.byKey(const Key('books-add-period')));
    await settle(t); // the FAB animates in with the tab change: a tap mid-animation can miss
    await t.tap(find.byKey(const Key('books-add-period')));
    await settle(t);
    if (find.byKey(const Key('period-save')).evaluate().isEmpty) {
      await t.tap(find.byKey(const Key('books-add-period')));
    }
    await pumpUntil(t, find.byKey(const Key('period-save')));
    final fyName = (t.widget<TextField>(find.byKey(const Key('period-name'))).controller!.text);
    await t.tap(find.byKey(const Key('period-save')));
    await pumpUntil(t, find.byKey(Key('period-lock-$fyName')));
    await t.tap(find.byKey(Key('period-lock-$fyName')));
    await pumpUntil(t, find.byKey(const Key('period-lock-confirm')));
    await t.tap(find.byKey(const Key('period-lock-confirm')));
    await pumpUntil(t, find.textContaining('Closed '));
    final dayB = DateTime.now().toIso8601String().substring(0, 10);
    final (stLocked, locked) =
        await a.call('POST', '/v1/expenses', {'date': dayB, 'category': fuel, 'amount': 10, 'method': 'cash'});
    expect(stLocked, 409, reason: '$locked');
    expect((locked['error'] as Map)['code'], 'period_locked');
    await t.tap(find.byKey(Key('period-lock-$fyName')));
    await pumpUntil(t, find.textContaining(' · Open'));
    final (stOpen, _) =
        await a.call('POST', '/v1/expenses', {'date': dayB, 'category': fuel, 'amount': 10, 'method': 'cash'});
    expect(stOpen, 201, reason: 'reopened');
    await t.pageBack();
    await settle(t);

    // ===== M13-B2: a loan through the UI — new lender, the schedule, money received, a prepayment that
    // re-schedules — and an insurance record. The books stay balanced with interest and principal apart.
    step('loans UI: add a loan with a new lender');
    await pumpUntil(t, find.byKey(const Key('money-loans')));
    await t.tap(find.byKey(const Key('money-loans')));
    await pumpUntil(t, find.byKey(const Key('loans-add')));
    await t.tap(find.byKey(const Key('loans-add')));
    await pumpUntil(t, find.byKey(const Key('party-new')));
    await t.tap(find.byKey(const Key('party-new')));
    await pumpUntil(t, find.byKey(const Key('party-new-name')));
    await t.enterText(find.byKey(const Key('party-new-name')), 'Co-op Bank $run');
    await t.tap(find.byKey(const Key('party-new-save')));
    await pumpUntil(t, find.text('Co-op Bank $run'));
    await t.ensureVisible(find.byKey(const Key('loan-principal')));
    await settle(t);
    await t.enterText(find.byKey(const Key('loan-principal')), '100000');
    await t.ensureVisible(find.byKey(const Key('loan-rate')));
    await settle(t);
    await t.enterText(find.byKey(const Key('loan-rate')), '12');
    await t.ensureVisible(find.byKey(const Key('loan-tenure')));
    await settle(t);
    await t.enterText(find.byKey(const Key('loan-tenure')), '12');
    await t.ensureVisible(find.byKey(const Key('loan-preview')));
    await settle(t);
    await t.tap(find.byKey(const Key('loan-preview')));
    await pumpUntil(t, find.byKey(const Key('loan-preview-result')));
    await t.ensureVisible(find.byKey(const Key('loan-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('loan-save')));
    await pumpUntil(t, find.byKey(const Key('loan-receive')));
    final (_, loansApi) = await a.call('GET', '/v1/loans');
    final loanApi = (loansApi['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['lender_name'] == 'Co-op Bank $run');
    final loanId = loanApi['id'] as String;
    expect(loanApi['outstanding'], 100000);

    step('loans UI: money received from the lender, then a 20,000 prepayment (same EMI, fewer months)');
    await t.tap(find.byKey(const Key('loan-receive')));
    await pumpUntil(t, find.byKey(const Key('loanpay-save')));
    await t.tap(find.byKey(const Key('loanpay-save')));
    await pollApi('/v1/loans/$loanId', (o) => o['disbursed'] == 100000, 'disbursement posted');
    await pumpUntil(t, find.byKey(const Key('loan-repay')));
    await t.tap(find.byKey(const Key('loan-repay')));
    await pumpUntil(t, find.byKey(const Key('loanpay-amount')));
    await t.ensureVisible(find.byKey(const Key('loanpay-amount')));
    await settle(t);
    await t.enterText(find.byKey(const Key('loanpay-amount')), '20000');
    await t.tap(find.byKey(const Key('loanpay-prepay')));
    await settle(t);
    await t.ensureVisible(find.byKey(const Key('loanpay-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('loanpay-save')));
    final loanAfter = await pollApi('/v1/loans/$loanId', (o) => o['outstanding'] == 80000, 'prepayment re-scheduled');
    final instsAfter = (loanAfter['installments'] as List).cast<Map<String, dynamic>>();
    expect(instsAfter.where((x) => x['prepayment'] != true).length, lessThan(12), reason: 'fewer months');
    final (_, accts) = await a.call('GET', '/v1/ledger/accounts');
    final loanAcct = (accts['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['system_key'] == 'loan:$loanId');
    expect(loanAcct['balance'], 80000, reason: 'principal off the loan account');
    expect((await a.call('GET', '/v1/ledger/reports/trial-balance')).$2['difference'], 0);
    await pumpUntil(t, find.byKey(const Key('loan-outstanding')));
    await t.pageBack();
    await settle(t);

    step('loans UI: an insurance record');
    await pumpUntil(t, find.byKey(const Key('loans-tab-finance')));
    await t.tap(find.byKey(const Key('loans-tab-finance')));
    await pumpUntil(t, find.byKey(const Key('finance-add')));
    await settle(t); // the FAB animates in with the tab change
    await t.tap(find.byKey(const Key('finance-add')));
    await settle(t);
    if (find.byKey(const Key('finance-title')).evaluate().isEmpty) await t.tap(find.byKey(const Key('finance-add')));
    await pumpUntil(t, find.byKey(const Key('finance-title')));
    await t.ensureVisible(find.byKey(const Key('finance-title')));
    await settle(t);
    await t.enterText(find.byKey(const Key('finance-title')), 'Crop cover $run');
    await t.ensureVisible(find.byKey(const Key('finance-amount')));
    await settle(t);
    await t.enterText(find.byKey(const Key('finance-amount')), '250000');
    await t.ensureVisible(find.byKey(const Key('finance-save')));
    await settle(t);
    await t.tap(find.byKey(const Key('finance-save')));
    await pollApi('/v1/finance-records?q=$run', (o) => (o['items'] as List).length == 1, 'finance record saved');
    await pumpUntil(t, find.text('Crop cover $run'));
    await t.pageBack();
    await settle(t);
    await goTab('Today');

    // ===== M13-B3: procurement — a request becomes an RFQ to three suppliers (UI), quotes come in (two by API,
    // one typed), the lowest landed cost is awarded (UI) → purchase order; goods arrive in two parts (the first
    // through the UI on time, the second a week late) → the supplier's on-time score drops.
    step('procurement UI: a request → RFQ to three suppliers');
    final sups = <Map<String, dynamic>>[];
    for (final n in ['A', 'B', 'C']) {
      final (stS, s) = await a.call('POST', '/v1/parties', {'kind': 'supplier', 'name': 'Supplier $n $run'});
      expect(stS, 201, reason: '$s');
      sups.add(s);
    }
    final (stPr, pr) = await a.call('POST', '/v1/purchase-requests', {
      'lines': [
        {'item_id': itemId, 'qty': 10},
      ],
    });
    expect(stPr, 201, reason: '$pr');
    Future<void> stockTab(String name) async {
      final f = find.descendant(of: find.byType(TabBar), matching: find.text(name));
      await pumpUntil(t, f);
      await t.ensureVisible(f);
      await settle(t);
      await t.tap(f);
      await settle(t);
    }
    Future<void> tapKey(Key k) async {
      await pumpUntil(t, find.byKey(k));
      await t.ensureVisible(find.byKey(k));
      await settle(t);
      await t.tap(find.byKey(k));
      await settle(t);
    }
    await openMore('more-stock', const Key('stock-add-item'));
    await stockTab('Requests');
    await tapKey(Key('request-rfq-${pr['id']}'));
    await pumpUntil(t, find.byKey(const Key('rfq-save')));
    for (final s in sups) {
      await tapKey(Key('rfq-supplier-${s['id']}'));
    }
    await tapKey(const Key('rfq-save'));
    await pumpUntil(t, find.byKey(const Key('rfq-page')));
    final (_, rfqs) = await a.call('GET', '/v1/rfqs?filter[request_id]=${pr['id']}');
    final rfq = (rfqs['items'] as List).single as Map<String, dynamic>;
    expect(rfq['parties'], 3);
    final (_, rfqFull) = await a.call('GET', '/v1/rfqs/${rfq['id']}');
    final rfqLine = ((rfqFull['lines'] as List).single as Map)['id'];
    for (final (s, price, freight) in [(sups[0], 160, 0), (sups[1], 152, 100)]) {
      final (stQ, q) = await a.call('POST', '/v1/quotes', {
        'rfq_id': rfq['id'], 'party_id': s['id'], 'delivery_days': 0, 'freight': freight,
        'lines': [
          {'rfq_line_id': rfqLine, 'price': price},
        ],
      });
      expect(stQ, 201, reason: '$q');
    }
    await t.pageBack(); // re-open the RFQ: it now shows the two quotes
    await settle(t);
    await stockTab('RFQs');
    await tapKey(Key('rfq-${rfq['id']}'));

    step('procurement UI: the third quote typed in; award the lowest landed cost → PO');
    await tapKey(const Key('rfq-add-quote'));
    await pumpUntil(t, find.byKey(const Key('quote-price-0')));
    await t.enterText(find.byKey(const Key('quote-price-0')), '150');
    await tapKey(const Key('quote-save'));
    await pollApi('/v1/rfqs/${rfq['id']}', (o) => (o['quotes'] as List).length == 3, 'third quote saved');
    final (_, cmp) = await a.call('GET', '/v1/rfqs/${rfq['id']}');
    final lowest = (cmp['quotes'] as List).cast<Map<String, dynamic>>().firstWhere((q) => q['lowest'] == true);
    expect(lowest['party_name'], 'Supplier C $run', reason: '150 beats 160 and 152 + 100 freight');
    // the quote cards are below the comparison in a lazy list: scroll until the award button is built
    await t.scrollUntilVisible(find.byKey(Key('quote-award-Supplier C $run')), 200,
        scrollable: find.descendant(of: find.byKey(const Key('rfq-page')), matching: find.byType(Scrollable)).first);
    await settle(t);
    await tapKey(Key('quote-award-Supplier C $run'));
    await tapKey(const Key('award-ok'));
    await pumpUntil(t, find.byKey(const Key('po-receive')));
    final (_, pos) = await a.call('GET', '/v1/purchases?filter[status]=ordered');
    final po = (pos['items'] as List).cast<Map<String, dynamic>>().firstWhere((p) => p['quote_id'] == lowest['id']);
    expect(po['po_no'], startsWith('PO'));
    expect(po['total'], 1500);

    step('procurement UI: 6 of 10 received on time; the rest a week late → on-time score drops');
    await tapKey(const Key('po-receive'));
    await pumpUntil(t, find.byKey(const Key('grn-recv-0')));
    await t.enterText(find.byKey(const Key('grn-recv-0')), '6');
    await tapKey(const Key('grn-save'));
    await pollApi('/v1/purchases/${po['id']}', (o) => (o['receipts'] as List).length == 1, 'first goods receipt');
    final late = DateTime.parse(po['expected_on'] as String).add(const Duration(days: 7));
    final lateOn = '${late.year}-${'${late.month}'.padLeft(2, '0')}-${'${late.day}'.padLeft(2, '0')}';
    final (stG, poDone) = await a.call('POST', '/v1/purchases/${po['id']}/receipts', {
      'date': lateOn,
      'lines': [
        {'purchase_line_id': ((po['lines'] as List).single as Map)['id'], 'qty_received': 4},
      ],
    });
    expect(stG, 200, reason: '$poDone');
    expect(poDone['status'], 'received');
    final (_, supC) = await a.call('GET', '/v1/parties/${lowest['party_id']}');
    expect((supC['score'] as Map)['on_time'], 3.5, reason: 'on time (5) then 7 days late (2)');
    expect((await a.call('GET', '/v1/ledger/reports/trial-balance')).$2['difference'], 0);
    await t.pageBack(); // PO page → RFQ page
    await settle(t);
    await t.pageBack(); // → Stock
    await settle(t);
    await goTab('Today');

    // ===== Roles on the phone: each signs in through the UI and sees only what the role allows
    // (the server side of every role × module is checked by TestRoleMatrix).
    final (_, orgRoles) = await a.call('GET', '/v1/org/roles');
    String roleId(String name) =>
        (orgRoles['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == name)['id'] as String;
    Future<(String, String)> member(String name, String login, String role) async {
      final (st, m) = await a.call('POST', '/v1/org/members',
          {'name': name, 'login': login, 'role_id': roleId(role), 'age_confirmed': true});
      expect(st, 201, reason: '$m');
      final temp = await Api.login('$codeA.$login', m['temporary_password'] as String);
      final (stc, _) = await temp.call('POST', '/v1/auth/password/change',
          {'current_password': m['temporary_password'], 'new_password': _newPassword});
      expect(stc, 204);
      return ('$codeA.$login', (m['member'] as Map)['id'] as String);
    }
    final nav = find.byWidgetPredicate((w) => w is NavigationBar || w is NavigationRail);
    Future<List<String>> tabs() async {
      await pumpUntil(t, nav);
      await settle(t);
      final shown = [
        for (final l in ['Today', 'Farm', 'Work', 'Money', 'Animals', 'Settings'])
          if (find.descendant(of: nav, matching: find.text(l)).evaluate().isNotEmpty) l,
      ];
      debugPrint('E2E TABS: $shown');
      return shown;
    }
    Future<void> switchUser(String username) async {
      await goTab('Settings');
      await signOutFromSettings(t);
      await signIn(t, username, _newPassword);
      await pumpUntil(t, nav);
      await settle(t);
    }

    step('roles UI: a field worker sees only their own task and ticks it done');
    final (fwUser, fwId) = await member('Kiran', 'kiran$run', 'Field worker');
    // a field of its own: the first field was sprayed earlier and is inside its re-entry interval (rei_active)
    final (stRf, roleField) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'Roles $run'});
    expect(stRf, 201, reason: '$roleField');
    final (stOwn, ownTask) = await a.call('POST', '/v1/activities', {
      'field_id': roleField['id'], 'type': typeId('weeding'), 'title': 'Kiran weeds $run', 'assignee_id': fwId,
      'due_at': DateTime.now().toUtc().toIso8601String(),
    });
    expect(stOwn, 201, reason: '$ownTask');
    final (stOther, otherTask) = await a.call('POST', '/v1/activities', {
      'field_id': roleField['id'], 'type': typeId('weeding'), 'title': 'Not Kiran $run',
      'due_at': DateTime.now().toUtc().toIso8601String(),
    });
    expect(stOther, 201, reason: '$otherTask');
    await switchUser(fwUser);
    expect(await tabs(), ['Today', 'Farm', 'Work', 'Money', 'Animals', 'Settings'],
        reason: 'Money = attendance; livestock is on again (previous step), no admin');
    await goTab('Work');
    await pumpUntil(t, find.text('Kiran weeds $run'));
    expect(find.text('Not Kiran $run'), findsNothing, reason: 'visibility=assigned: only their own tasks');
    await t.tap(find.byKey(Key('done-${ownTask['id']}')));
    await settle(t);
    await pollApi('/v1/activities/${ownTask['id']}', (o) => o['status'] == 'done', 'worker ticked the task done');
    await goTab('Farm');
    await settle(t);
    expect(find.byKey(const Key('farm-add')), findsNothing, reason: 'no structure.create');

    step('roles UI: a viewer sees farm and tasks but cannot add anything');
    final (viewerUser, _) = await member('Meena', 'meena$run', 'Viewer');
    await switchUser(viewerUser);
    expect(await tabs(), ['Today', 'Farm', 'Work', 'Money', 'Animals', 'Settings']);
    expect(find.byKey(const Key('record')), findsNothing, reason: 'Today: no + Record');
    await goTab('Work');
    await pumpUntil(t, find.text('Not Kiran $run'));
    expect(find.byKey(Key('done-${otherTask['id']}')), findsNothing, reason: 'no activities.edit');
    expect(find.byType(FloatingActionButton), findsNothing);
    await goTab('Farm');
    await pumpUntil(t, find.textContaining('Home $run'));
    expect(find.byKey(const Key('farm-add')), findsNothing);

    step('roles UI: an accountant sees money, not farm or work; the server refuses a task');
    final (acctUser, _) = await member('Sunita', 'sunita$run', 'Accountant');
    await switchUser(acctUser);
    expect(await tabs(), ['Today', 'Money', 'Animals', 'Settings'], reason: 'no structure/activities view');
    expect(find.byKey(const Key('record')), findsNothing);
    final acct = await Api.login(acctUser, _newPassword);
    expect((await acct.call('POST', '/v1/activities', {'field_id': field['id'], 'type': typeId('weeding'), 'title': 'x'})).$1,
        403);
    expect((await acct.call('GET', '/v1/expenses')).$1, 200);
    await goTab('Money');
    await pumpUntil(t, find.byKey(const Key('money-books')));
    expect((await acct.call('GET', '/v1/ledger/reports/trial-balance')).$1, 200, reason: 'accountant reads the books');

    step('ALL DONE');
  }
}

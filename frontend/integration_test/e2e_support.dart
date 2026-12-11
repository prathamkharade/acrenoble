// Shared helpers for the end-to-end tests (Android emulator / Chrome against the real API): app start, sign-in,
// TOTP, the API client, step logging and the failure wrapper. Each *_test.dart in this folder uses them.
import 'dart:ui' show PlatformDispatcher;

import 'package:app/app/app.dart';
import 'package:app/bootstrap.dart';
import 'package:app/core/config/env.dart';
import 'package:crypto/crypto.dart';
import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

const e2eAdminUser = String.fromEnvironment('E2E_ADMIN_USER');
const e2eAdminPassword = String.fromEnvironment('E2E_ADMIN_PASSWORD');
const e2eTotpSecret = String.fromEnvironment('E2E_TOTP_SECRET');
const e2eNewPassword = 'e2e-owner-password-1';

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
  final h = Hmac(sha1, _base32(e2eTotpSecret)).convert(msg).bytes;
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
        data: {'username': e2eAdminUser, 'password': e2eAdminPassword, 'totp_code': code},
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


/// Starts the real app; error handling goes back to the test framework (otherwise a failing expectation hangs).
Future<void> startApp() async {
  final onError = FlutterError.onError;
  final onPlatformError = PlatformDispatcher.instance.onError;
  await bootstrap(() => const App());
  FlutterError.onError = onError;
  PlatformDispatcher.instance.onError = onPlatformError;
}

/// Runs one e2e flow: E2E_STOP_AFTER ends it quietly, a failure names the last step reached.
Future<void> runE2E(WidgetTester t, Future<void> Function(WidgetTester) flow) async {
  try {
    await flow(t);
  } on _Stop {
    return;
  } catch (e, st) {
    debugPrint('E2E STACK: $st');
    // Debugging aid: --dart-define=E2E_HOLD_ON_FAIL=SECONDS keeps the page open for a DevTools screenshot.
    const hold = int.fromEnvironment('E2E_HOLD_ON_FAIL');
    if (hold > 0) await Future<void>.delayed(const Duration(seconds: hold));
    throw TestFailure('E2E failed after step "$_reached": ${e is TestFailure ? e.message : e}');
  }
}

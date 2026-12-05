// Browser end-to-end test for milestones M0 and M1: the real app in Chrome against the real API.
//
// UI steps drive screens that exist; steps whose screens are not built yet (role/member editor,
// farmer catalogue picker) call the API with the user's own login and are marked [API].
//
// Needs: Postgres + `task api` (CORS_ORIGINS must include http://localhost:5000), a super admin
// made with `app create-admin` (its otpauth URI holds the TOTP secret), chromedriver on 4444:
//   flutter drive --driver=test_driver/integration_test.dart --target=integration_test/e2e_flow_test.dart \
//     -d web-server --browser-name=chrome --web-port 5000 \
//     --dart-define=E2E_ADMIN_USER=e2eadmin --dart-define=E2E_ADMIN_PASSWORD=... --dart-define=E2E_TOTP_SECRET=...
// CI runs exactly this (.github/workflows/ci.yml, job e2e-web).
import 'package:app/app/app.dart';
import 'package:app/bootstrap.dart';
import 'package:app/core/config/env.dart';
import 'package:crypto/crypto.dart';
import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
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
  throw TestFailure('Timed out waiting for $f');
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

  static Future<Api> login(String username, String password) async {
    final r = await _dio.post<Map<String, dynamic>>('/v1/auth/login', data: {'username': username, 'password': password});
    expect(r.statusCode, 200, reason: 'login $username: ${r.data}');
    return Api._(r.data!['access_token'] as String);
  }

  Future<(int, Map<String, dynamic>)> call(String method, String path, [Object? body]) async {
    final r = await _dio.request<Map<String, dynamic>>(path,
        data: body, options: Options(method: method, headers: {'Authorization': 'Bearer $token'}));
    return (r.statusCode!, r.data ?? const <String, dynamic>{});
  }
}

// ---- UI steps
Future<void> signIn(WidgetTester t, String username, String password, {bool totp = false}) async {
  await pumpUntil(t, find.widgetWithText(TextField, 'Username'));
  await t.enterText(find.widgetWithText(TextField, 'Username'), username);
  await t.enterText(find.widgetWithText(TextField, 'Password'), password);
  await t.tap(find.widgetWithText(FilledButton, 'Sign in'));
  if (totp) {
    await pumpUntil(t, find.widgetWithText(TextField, '6-digit code'));
    await t.enterText(find.widgetWithText(TextField, '6-digit code'), await freshTotp());
    await t.tap(find.widgetWithText(FilledButton, 'Sign in'));
  }
}

Future<void> signOutFromSettings(WidgetTester t) async {
  await pumpUntil(t, find.text('Sign out'));
  await t.tap(find.text('Sign out').first);
  await pumpUntil(t, find.widgetWithText(TextField, 'Username'));
}

Future<void> tapMenu(WidgetTester t, String rowText, String tooltip, String action) async {
  final row = find.ancestor(of: find.textContaining(rowText), matching: find.byType(ListTile)).first;
  await t.tap(find.descendant(of: row, matching: find.byTooltip(tooltip)));
  await pumpUntil(t, find.text(action));
  await t.tap(find.text(action).last);
}

/// Enrols a farm through the admin UI and returns (username, temporary password).
Future<(String, String)> enrolViaUi(WidgetTester t, String code) async {
  await t.tap(find.text('Enrol farm'));
  await pumpUntil(t, find.widgetWithText(TextField, 'Farm code (username prefix)'));
  await t.enterText(find.widgetWithText(TextField, 'Farm code (username prefix)'), code);
  await t.enterText(find.widgetWithText(TextField, 'Farm name'), 'E2E farm $code');
  await t.tap(find.text('State'));
  await pumpUntil(t, find.text('Maharashtra'));
  await t.tap(find.text('Maharashtra').last);
  await t.pumpAndSettle();
  await t.enterText(find.widgetWithText(TextField, 'Owner name'), 'Owner $code');
  await t.enterText(find.widgetWithText(TextField, 'Owner login (after the dot)'), 'owner');
  await t.tap(find.text('The owner is 18 or older'));
  await t.tap(find.widgetWithText(FilledButton, 'Enrol'));
  await pumpUntil(t, find.text('Temporary password'));
  final text = t.widget<SelectableText>(find.byType(SelectableText)).data!;
  final user = RegExp(r'Username: (\S+)').firstMatch(text)!.group(1)!;
  final pw = RegExp(r'Password: (\S+)').firstMatch(text)!.group(1)!;
  await t.tap(find.text('Done'));
  await pumpUntil(t, find.textContaining('· $code'));
  return (user, pw);
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('M0 + M1: enrol, forced password change, permissions, catalogue approval, lookup rename', (t) async {
    expect(_totpSecret, isNotEmpty, reason: 'pass --dart-define=E2E_TOTP_SECRET');
    final run = DateTime.now().millisecondsSinceEpoch % 100000000;
    final codeA = 'e2ea$run', codeB = 'e2eb$run';
    final pesticide = 'E2E Neem $run';

    await bootstrap(() => const App());

    // ===== M0: admin signs in with password + TOTP and lands in the admin panel
    await signIn(t, _adminUser, _adminPassword, totp: true);
    await pumpUntil(t, find.text('Admin panel'));

    // M0: admin enrols two farms (UI) and gets each owner's temporary password
    final (ownerA, tempA) = await enrolViaUi(t, codeA);
    expect(ownerA, '$codeA.owner');
    final (ownerB, tempB) = await enrolViaUi(t, codeB);
    await t.tap(find.byTooltip('Settings'));
    await signOutFromSettings(t);

    // M0: owner A must replace the temporary password before anything else (UI)
    await signIn(t, ownerA, tempA);
    await pumpUntil(t, find.text('Set your own password'));
    await t.enterText(find.widgetWithText(TextField, 'Temporary or current password'), tempA);
    await t.enterText(find.widgetWithText(TextField, 'New password'), _newPassword);
    await t.enterText(find.widgetWithText(TextField, 'Repeat new password'), _newPassword);
    await t.tap(find.text('Save password'));
    await pumpUntil(t, find.text('Settings'));
    expect(find.text('Set your own password'), findsNothing);
    expect(find.text('Admin panel'), findsNothing, reason: 'farmers never reach the admin panel');

    // [API] M0: role without money/member rights → member is denied; other org's ids → 404
    final a = await Api.login(ownerA, _newPassword);
    var (st, role) = await a.call('POST', '/v1/org/roles', {
      'name': 'Helper', 'permissions': ['crops.view', 'catalog.view'], 'see_money': false});
    expect(st, 201, reason: '$role');
    final (st2, mem) = await a.call('POST', '/v1/org/members',
        {'name': 'Ravi', 'login': 'ravi', 'role_id': role['id'], 'age_confirmed': true});
    expect(st2, 201, reason: '$mem');
    final memTemp = await Api.login('$codeA.ravi', mem['temporary_password'] as String);
    (st, _) = await memTemp.call('POST', '/v1/auth/password/change',
        {'current_password': mem['temporary_password'], 'new_password': _newPassword});
    expect(st, 204);
    final ravi = await Api.login('$codeA.ravi', _newPassword);
    final (_, acc) = await ravi.call('GET', '/v1/org/access');
    expect(acc['see_money'], false);
    (st, _) = await ravi.call('GET', '/v1/org/members');
    expect(st, 404, reason: 'a module without .view does not exist for the member');

    final bTemp = await Api.login(ownerB, tempB);
    (st, _) = await bTemp.call('POST', '/v1/auth/password/change', {'current_password': tempB, 'new_password': _newPassword});
    expect(st, 204);
    final b = await Api.login(ownerB, _newPassword);
    (st, _) = await b.call('GET', '/v1/org/roles/${role['id']}');
    expect(st, 404, reason: "another org's ids answer 404");

    // [API] M1: farmer A adds a pesticide → only org A sees it
    final (st3, item) = await a.call('POST', '/v1/catalog', {
      'kind': 'pesticide', 'name': pesticide, 'attrs': {'active_ingredient': 'Azadirachtin', 'phi_days': 3}});
    expect(st3, 201, reason: '$item');
    expect(item['status'], 'pending');
    bool sees(Map<String, dynamic> page) => (page['items'] as List).any((x) => (x as Map)['id'] == item['id']);
    expect(sees((await a.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isTrue);
    expect(sees((await b.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isFalse);

    // M1: admin approves it in the Catalogue review queue (UI)
    await t.tap(find.text('Settings').last);
    await signOutFromSettings(t);
    await signIn(t, _adminUser, _adminPassword, totp: true);
    await pumpUntil(t, find.text('Admin panel'));
    await t.tap(find.text('Catalogue'));
    await pumpUntil(t, find.textContaining(pesticide));
    await tapMenu(t, pesticide, 'Actions', 'Approve');
    await pumpUntil(t, find.text('Approved'));

    // [API] M1: now the second org sees it
    expect(sees((await b.call('GET', '/v1/catalog?q=${Uri.encodeQueryComponent(pesticide)}')).$2), isTrue);

    // M1: add and rename a lookup value (UI); the new label is what every client receives
    await t.tap(find.text('Lookups'));
    await pumpUntil(t, find.text('List'));
    await t.tap(find.byType(DropdownButtonFormField<String>));
    await pumpUntil(t, find.text('Soil type'));
    await t.tap(find.text('Soil type').last);
    await t.pumpAndSettle();
    await t.tap(find.byTooltip('Add value'));
    await pumpUntil(t, find.widgetWithText(TextField, 'Code (never changes)'));
    await t.enterText(find.widgetWithText(TextField, 'Code (never changes)'), 'e2e$run');
    await t.enterText(find.widgetWithText(TextField, 'English label'), 'E2E soil $run');
    await t.tap(find.text('Save'));
    await pumpUntil(t, find.textContaining('E2E soil $run'));
    final row = find.ancestor(of: find.textContaining('E2E soil $run'), matching: find.byType(ListTile)).first;
    await t.tap(find.descendant(of: row, matching: find.byType(PopupMenuButton<String>)));
    await pumpUntil(t, find.text('Rename'));
    await t.tap(find.text('Rename'));
    await pumpUntil(t, find.widgetWithText(TextField, 'English label'));
    await t.enterText(find.widgetWithText(TextField, 'English label'), 'E2E renamed $run');
    await t.tap(find.text('Save'));
    await pumpUntil(t, find.text('Renamed everywhere'));
    final (_, soil) = await a.call('GET', '/v1/ref/lookups/soil_type');
    final v = (soil['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == 'e2e$run');
    expect((v['labels'] as Map)['en'], 'E2E renamed $run');
  });
}

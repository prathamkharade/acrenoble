// M10c-B3: phone notifications — the app registers its push token after sign-in (not for platform admins or
// before the forced password change), forgets it on sign-out, follows token refreshes, routes taps, and the
// Notifications page saves each switch with PUT /v1/me/notifications.
import 'dart:async';
import 'dart:io';

import 'package:app/core/network/api_client.dart';
import 'package:app/core/push/push.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/auth/application/auth_controller.dart';
import 'package:app/features/settings/notifications_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Transport implements PushTransport {
  String? next = 'fcm-token-aaaaaaaaaaaaaaaaaaaa';
  final refresh = StreamController<String>.broadcast();
  @override
  Future<String?> token() async => next;
  @override
  Stream<String> get onTokenRefresh => refresh.stream;
  @override
  Stream<Map<String, dynamic>> get onOpened => const Stream.empty();
  @override
  String get platform => 'android';
}

class _Auth extends AuthController {
  _Auth(this.initial);
  final AuthState initial;
  @override
  AuthState build() => initial;
  void become(AuthState s) => state = s;
}

/// Records requests and answers like the server.
Dio _dio(List<RequestOptions> log) {
  final d = Dio(BaseOptions(baseUrl: 'http://test'));
  d.interceptors.add(
    InterceptorsWrapper(
      onRequest: (o, h) {
        log.add(o);
        final prefs = {'alerts': true, 'digest': true, 'tasks': true, 'push_enabled': true};
        if (o.path == '/v1/me/notifications' && o.method == 'PUT') prefs.addAll((o.data as Map).cast<String, bool>());
        h.resolve(
          Response(
            requestOptions: o,
            statusCode: o.path == '/v1/me/notifications' ? 200 : 204,
            data: o.path == '/v1/me/notifications' ? prefs : null,
          ),
        );
      },
    ),
  );
  return d;
}

ProviderContainer _container(_Transport t, AuthState auth, List<RequestOptions> log) => ProviderContainer(
  overrides: [
    pushTransportProvider.overrideWithValue(t),
    dioProvider.overrideWithValue(_dio(log)),
    authControllerProvider.overrideWith(() => _Auth(auth)),
  ],
);

Future<void> _settle() => Future<void>.delayed(const Duration(milliseconds: 50));

/// Waits (up to 5 s) until [ok] holds — the controller works asynchronously.
Future<void> _until(bool Function() ok) async {
  for (var i = 0; i < 100 && !ok(); i++) {
    await Future<void>.delayed(const Duration(milliseconds: 50));
  }
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('push').path));
  const member = AuthSignedIn(User(id: 'u1', orgId: 'o1'));

  test('registers after sign-in, follows refreshes, forgets on sign-out', () async {
    final t = _Transport();
    final log = <RequestOptions>[];
    final c = _container(t, member, log);
    addTearDown(c.dispose);
    c.listen(pushControllerProvider, (_, _) {});
    await _until(() => c.read(pushControllerProvider) != null);
    expect(log.single.method, 'POST');
    expect(log.single.path, '/v1/me/push-devices');
    expect(log.single.data, {'token': 'fcm-token-aaaaaaaaaaaaaaaaaaaa', 'platform': 'android'});
    expect(c.read(pushControllerProvider), 'fcm-token-aaaaaaaaaaaaaaaaaaaa');

    t.refresh.add('fcm-token-bbbbbbbbbbbbbbbbbbbb');
    await _until(() => log.length == 2);
    expect(log.last.data['token'], 'fcm-token-bbbbbbbbbbbbbbbbbbbb');

    await c.read(pushControllerProvider.notifier).unregister();
    expect(log.last.method, 'DELETE');
    expect(log.last.data, {'token': 'fcm-token-bbbbbbbbbbbbbbbbbbbb'});
    expect(c.read(pushControllerProvider), isNull);
    final n = log.length;
    await c.read(pushControllerProvider.notifier).unregister();
    expect(log.length, n, reason: 'nothing to forget twice');
  });

  test('no token: platform admin, password change pending, permission denied', () async {
    for (final (auth, token) in [
      (const AuthSignedIn(User(id: 'a', platformRole: 'support')), 'fcm-token-aaaaaaaaaaaaaaaaaaaa'),
      (const AuthSignedIn(User(id: 'b', orgId: 'o1', mustChangePassword: true)), 'fcm-token-aaaaaaaaaaaaaaaaaaaa'),
      (member, null),
      (const AuthSignedOut(), 'fcm-token-aaaaaaaaaaaaaaaaaaaa'),
    ]) {
      final t = _Transport()..next = token;
      final log = <RequestOptions>[];
      final c = _container(t, auth, log);
      c.listen(pushControllerProvider, (_, _) {});
      await _settle();
      expect(log, isEmpty, reason: '$auth');
      c.dispose();
    }
  });

  test('registers once the forced password change is done', () async {
    final log = <RequestOptions>[];
    final c = _container(_Transport(), const AuthSignedIn(User(id: 'b', orgId: 'o1', mustChangePassword: true)), log);
    addTearDown(c.dispose);
    c.listen(pushControllerProvider, (_, _) {});
    await _settle();
    expect(log, isEmpty);
    (c.read(authControllerProvider.notifier) as _Auth).become(const AuthSignedIn(User(id: 'b', orgId: 'o1')));
    await _until(() => log.isNotEmpty);
    expect(log.single.path, '/v1/me/push-devices');
  });

  test('taps open the right screen', () {
    expect(routeForPush({'type': 'alert', 'alert_id': 'x'}), '/settings/insights');
    expect(routeForPush({'type': 'cover'}), '/');
    expect(routeForPush({'type': 'digest'}), '/');
    expect(routeForPush({'type': 'weird'}), isNull);
  });

  testWidgets('Notifications page saves each switch', (tester) async {
    final log = <RequestOptions>[];
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          pushTransportProvider.overrideWithValue(_Transport()),
          dioProvider.overrideWithValue(_dio(log)),
          authControllerProvider.overrideWith(() => _Auth(member)),
        ],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: NotificationsPage(),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('push-status')), findsNothing, reason: 'server on and this phone registered');
    await tester.tap(find.byKey(const Key('notify-digest')));
    await tester.pumpAndSettle();
    final put = log.lastWhere((o) => o.method == 'PUT');
    expect(put.data, {'digest': false});
    final sw = tester.widget<SwitchListTile>(find.byKey(const Key('notify-digest')));
    expect(sw.value, isFalse);
  });
}

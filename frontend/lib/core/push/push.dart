import 'dart:async';

import 'package:dio/dio.dart';
import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../features/auth/application/auth_controller.dart';
import '../config/env.dart';
import '../network/api_client.dart';

/// Phone notifications (FCM). The app registers its token with `POST /v1/me/push-devices` after sign-in and
/// forgets it on sign-out. Off unless the public Firebase client config (FIREBASE_* in env/*.env) is set. On the
/// web it also needs FIREBASE_VAPID_KEY (FCM web push; `web/firebase-messaging-sw.js` shows the notifications).
/// The server sends only when it has FCM_SERVICE_ACCOUNT; see docs/BACKEND.md "Push".
abstract class PushTransport {
  /// Asks for permission when needed; null = no token (off, denied or unsupported).
  Future<String?> token();
  Stream<String> get onTokenRefresh;

  /// Data of notifications the user tapped (app in background or started by the tap).
  Stream<Map<String, dynamic>> get onOpened;
  String get platform;
}

class NoPushTransport implements PushTransport {
  const NoPushTransport();
  @override
  Future<String?> token() async => null;
  @override
  Stream<String> get onTokenRefresh => const Stream.empty();
  @override
  Stream<Map<String, dynamic>> get onOpened => const Stream.empty();
  @override
  String get platform => 'android';
}

class FirebasePushTransport implements PushTransport {
  FirebasePushTransport._();
  bool _ready = false;
  final _opened = StreamController<Map<String, dynamic>>.broadcast();

  static PushTransport create() {
    if (!webPushReady(isWeb: kIsWeb, platform: defaultTargetPlatform, vapidKey: Env.firebaseVapidKey)) {
      return const NoPushTransport();
    }
    if (Env.firebaseApiKey.isEmpty || Env.firebaseAppId.isEmpty) return const NoPushTransport();
    return FirebasePushTransport._();
  }

  Future<bool> _init() async {
    if (_ready) return true;
    try {
      await Firebase.initializeApp(
        options: FirebaseOptions(
          apiKey: Env.firebaseApiKey,
          appId: Env.firebaseAppId,
          messagingSenderId: Env.firebaseSenderId,
          projectId: Env.firebaseProjectId,
        ),
      );
      FirebaseMessaging.onMessageOpenedApp.listen((m) => _opened.add(m.data));
      final first = await FirebaseMessaging.instance.getInitialMessage();
      if (first != null) _opened.add(first.data);
      _ready = true;
    } catch (e) {
      debugPrint('push: Firebase init failed: $e');
    }
    return _ready;
  }

  @override
  Future<String?> token() async {
    if (!await _init()) return null;
    final s = await FirebaseMessaging.instance.requestPermission();
    if (s.authorizationStatus == AuthorizationStatus.denied) return null;
    // The HTTP v1 API's `token` target takes this registration token (the newer FID direct-send is not used).
    // ignore: deprecated_member_use
    return FirebaseMessaging.instance.getToken(vapidKey: kIsWeb ? Env.firebaseVapidKey : null);
  }

  @override
  // ignore: deprecated_member_use
  Stream<String> get onTokenRefresh => _ready ? FirebaseMessaging.instance.onTokenRefresh : const Stream.empty();

  @override
  Stream<Map<String, dynamic>> get onOpened => _opened.stream;

  @override
  String get platform => kIsWeb
      ? 'web'
      : defaultTargetPlatform == TargetPlatform.iOS
      ? 'ios'
      : 'android';
}

/// Whether this build may register for push: Android/iOS always (with the Firebase config), the web only with
/// a VAPID key, desktop never.
bool webPushReady({required bool isWeb, required TargetPlatform platform, required String vapidKey}) {
  if (isWeb) return vapidKey.isNotEmpty;
  return platform == TargetPlatform.android || platform == TargetPlatform.iOS;
}

final pushTransportProvider = Provider<PushTransport>((_) => FirebasePushTransport.create());

/// Where a tapped notification leads (null = stay).
String? routeForPush(Map<String, dynamic> data) => switch (data['type']) {
  'alert' => '/settings/insights',
  'cover' || 'digest' => '/',
  _ => null,
};

/// The token registered for the signed-in member (null = none). Kept alive by the App widget.
class PushController extends Notifier<String?> {
  StreamSubscription<String>? _refresh;

  @override
  String? build() {
    ref.onDispose(() => _refresh?.cancel());
    ref.read(authControllerProvider.notifier).onBeforeSignOut(unregister);
    ref.listen<AuthState>(authControllerProvider, (prev, next) {
      if (next is AuthSignedIn && stateOrNull == null) unawaited(register()); // also after the forced password change
    }, fireImmediately: true);
    return null;
  }

  Future<void> register() async {
    final auth = ref.read(authControllerProvider);
    if (auth is! AuthSignedIn || auth.user.isPlatformAdmin || auth.user.mustChangePassword) return;
    final t = ref.read(pushTransportProvider);
    try {
      final token = await t.token();
      if (token == null || !ref.mounted) return;
      await _send(token, t.platform);
      _refresh ??= t.onTokenRefresh.listen((n) => unawaited(_send(n, t.platform)));
    } catch (e) {
      debugPrint('push: register failed: $e'); // retried at the next sign-in / app start
    }
  }

  Future<void> _send(String token, String platform) async {
    await ref.read(dioProvider).post<void>('/v1/me/push-devices', data: {'token': token, 'platform': platform});
    if (ref.mounted) state = token;
  }

  /// Called before sign-out so this phone stops getting the member's notifications.
  Future<void> unregister() async {
    final token = state;
    if (token == null) return;
    state = null;
    try {
      await ref.read(dioProvider).delete<void>('/v1/me/push-devices', data: {'token': token});
    } on DioException catch (_) {
      /* the server forgets it after 270 days unused */
    }
  }
}

final pushControllerProvider = NotifierProvider<PushController, String?>(PushController.new);

/// Taps on notifications (App navigates with [routeForPush]).
final pushOpenedProvider = StreamProvider<Map<String, dynamic>>((ref) => ref.watch(pushTransportProvider).onOpened);

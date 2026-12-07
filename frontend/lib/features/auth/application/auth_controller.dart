import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';

class User {
  const User({
    required this.id,
    this.email,
    this.username,
    this.name = '',
    this.role = 'user',
    this.platformRole = 'none',
    this.mustChangePassword = false,
    this.orgId,
  });
  final String id;
  final String? email;
  final String? username;
  final String name;
  final String role;
  final String platformRole; // none | super_admin | support | catalog_editor
  final bool mustChangePassword;
  final String? orgId;

  bool get isPlatformAdmin => platformRole != 'none';
  String get displayName => name.isNotEmpty ? name : (username ?? email ?? '');

  factory User.fromJson(Map<String, dynamic> j) => User(
        id: j['id'] as String,
        email: j['email'] as String?,
        username: j['username'] as String?,
        name: j['name'] as String? ?? '',
        role: j['role'] as String? ?? 'user',
        platformRole: j['platform_role'] as String? ?? 'none',
        mustChangePassword: j['must_change_password'] as bool? ?? false,
        orgId: j['org_id'] as String?,
      );

  Map<String, dynamic> toJson() => {
        'id': id,
        'email': email,
        'username': username,
        'name': name,
        'role': role,
        'platform_role': platformRole,
        'must_change_password': mustChangePassword,
        'org_id': orgId,
      };
}

sealed class AuthState {
  const AuthState();
}

class AuthUnknown extends AuthState {
  const AuthUnknown();
}

class AuthSignedOut extends AuthState {
  const AuthSignedOut();
}

class AuthSignedIn extends AuthState {
  const AuthSignedIn(this.user);
  final User user;
}

/// Owns the session lifecycle. UI calls these methods and catches ApiException.
class AuthController extends Notifier<AuthState> {
  Dio get _dio => ref.read(dioProvider);
  TokenManager get _tokens => ref.read(tokenManagerProvider);

  @override
  AuthState build() {
    final sub = _tokens.onSessionExpired.listen((_) => state = const AuthSignedOut());
    ref.onDispose(sub.cancel);
    unawaited(_restore());
    return const AuthUnknown();
  }

  Future<void> _restore() async {
    try {
      final res = await _tokens.refreshSession();
      state = res == null ? const AuthSignedOut() : AuthSignedIn(User.fromJson(res['user'] as Map<String, dynamic>));
    } catch (_) {
      // Offline at launch: let the user in with cached data if we had a session before.
      final cached = LocalCache.getJson<Map<String, dynamic>>('me');
      state = cached == null ? const AuthSignedOut() : AuthSignedIn(User.fromJson(cached));
    }
  }

  Future<T> _call<T>(Future<T> Function() fn) async {
    try {
      return await fn();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> _signedIn(Map<String, dynamic> body) async {
    await _tokens.save(body);
    final user = body['user'] as Map<String, dynamic>;
    await LocalCache.putJson('me', user);
    state = AuthSignedIn(User.fromJson(user));
  }

  /// Username + password. Platform admins also send [totpCode]; the server answers
  /// `totp_required` first so the UI knows to ask for it.
  Future<void> signIn(String username, String password, {String? totpCode}) => _call(() async {
        final r = await _dio.post<Map<String, dynamic>>('/v1/auth/login', data: {
          'username': username.trim().toLowerCase(),
          'password': password,
          if (totpCode != null && totpCode.isNotEmpty) 'totp_code': totpCode,
        });
        await _signedIn(r.data!);
      });

  /// Replaces a temporary password; required before any farm data is served.
  Future<void> changePassword(String current, String next) => _call(() async {
        await _dio.post<void>('/v1/auth/password/change', data: {'current_password': current, 'new_password': next});
        final s = state;
        if (s is AuthSignedIn) {
          final u = User.fromJson({...s.user.toJson(), 'must_change_password': false});
          await LocalCache.putJson('me', u.toJson());
          state = AuthSignedIn(u);
        }
      });

  /// Work that needs the session one last time (e.g. forgetting this phone's push token). Registered by
  /// providers that depend on auth, so auth does not depend on them (no circular dependency).
  final _beforeSignOut = <Future<void> Function()>[];
  void onBeforeSignOut(Future<void> Function() f) => _beforeSignOut.add(f);

  Future<void> signOut({bool everywhere = false}) async {
    for (final f in _beforeSignOut) {
      try {
        await f();
      } catch (_) {/* never block sign-out */}
    }
    try {
      await _dio.request<void>(everywhere ? '/v1/me/sessions' : '/v1/auth/logout',
          options: Options(method: everywhere ? 'DELETE' : 'POST'));
    } catch (_) {/* sign out locally regardless */}
    await _tokens.clear();
    await LocalCache.clearUserData();
    state = const AuthSignedOut();
  }

  /// Called after account deletion.
  Future<void> forgetLocally() async {
    await _tokens.clear();
    await LocalCache.clearUserData();
    state = const AuthSignedOut();
  }
}

final authControllerProvider = NotifierProvider<AuthController, AuthState>(AuthController.new);

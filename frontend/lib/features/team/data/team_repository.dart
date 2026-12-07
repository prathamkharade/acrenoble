import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';

/// A member of the org (`/v1/org/members`).
class Member {
  Member(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get name => json['name'] as String? ?? '';
  String get username => json['username'] as String? ?? '';
  String get title => json['title'] as String? ?? '';
  String get roleId => json['role_id'] as String? ?? '';
  String get roleName => json['role_name'] as String? ?? '';
  bool get isOwner => json['is_owner'] == true;
  bool get active => json['active'] != false;
  bool get mustChangePassword => json['must_change_password'] == true;
  int get version => (json['version'] as num?)?.toInt() ?? 1;
}

/// A role (`/v1/org/roles`): permission codes like "activities.edit".
class Role {
  Role(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get name => json['name'] as String? ?? '';
  bool get isOwner => json['is_owner'] == true;
  bool get seeMoney => json['see_money'] == true;
  String get visibility => json['visibility'] as String? ?? 'all';
  Set<String> get permissions => {for (final c in (json['permissions'] as List? ?? const [])) c as String};
  int get members => (json['members'] as num?)?.toInt() ?? 0;
  int get version => (json['version'] as num?)?.toInt() ?? 1;
}

/// One permission module (`/v1/org/permissions`).
class PermModule {
  const PermModule(this.key, this.group, this.actions, this.money);
  final String key, group;
  final List<String> actions;
  final bool money;
}

/// Members, roles and org settings. All online-only: access changes must reach the server at once.
class TeamRepository {
  TeamRepository(this._dio);
  final Dio _dio;

  Future<T> _call<T>(Future<T> Function() f) async {
    try {
      return await f();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<PageData<Member>> members(ListQuery q, String? cursor) => _call(() async {
    final r = await _dio.get<Map<String, dynamic>>('/v1/org/members', queryParameters: q.toParams(cursor));
    return PageData.fromJson(r.data!, Member.new);
  });

  /// Returns the new member and their one-time temporary password.
  Future<(Member, String)> addMember(Map<String, dynamic> body) => _call(() async {
    final r = await _dio.post<Map<String, dynamic>>('/v1/org/members', data: body);
    return (Member((r.data!['member'] as Map).cast<String, dynamic>()), r.data!['temporary_password'] as String);
  });

  Future<Member> updateMember(String id, Map<String, dynamic> body) => _call(() async {
    final r = await _dio.patch<Map<String, dynamic>>('/v1/org/members/$id', data: body);
    return Member(r.data!);
  });

  Future<String> resetPassword(String id) => _call(() async {
    final r = await _dio.post<Map<String, dynamic>>('/v1/org/members/$id/reset-password', data: const {});
    return r.data!['temporary_password'] as String;
  });

  Future<void> removeMember(String id) => _call(() => _dio.delete<void>('/v1/org/members/$id'));

  Future<List<Role>> roles() => _call(() async {
    final r = await _dio.get<Map<String, dynamic>>('/v1/org/roles');
    return [for (final x in (r.data!['items'] as List)) Role((x as Map).cast<String, dynamic>())];
  });

  Future<Role> saveRole(String? id, Map<String, dynamic> body) => _call(() async {
    final r = id == null
        ? await _dio.post<Map<String, dynamic>>('/v1/org/roles', data: body)
        : await _dio.patch<Map<String, dynamic>>('/v1/org/roles/$id', data: body);
    return Role(r.data!);
  });

  Future<void> deleteRole(String id) => _call(() => _dio.delete<void>('/v1/org/roles/$id'));

  Future<List<PermModule>> permissions() => _call(() async {
    final r = await _dio.get<Map<String, dynamic>>('/v1/org/permissions');
    return [
      for (final m in (r.data!['modules'] as List).cast<Map<String, dynamic>>())
        PermModule(m['key'] as String, m['group'] as String, (m['actions'] as List).cast<String>(), m['money'] == true),
    ];
  });

  /// `GET /v1/org`: code, overrides, format, version (for Settings → Farm settings).
  Future<Map<String, dynamic>> org() => _call(() async => (await _dio.get<Map<String, dynamic>>('/v1/org')).data!);

  Future<void> updateSettings(Map<String, dynamic> body) =>
      _call(() => _dio.patch<void>('/v1/org/settings', data: body));
}

final teamRepositoryProvider = Provider((ref) => TeamRepository(ref.watch(dioProvider)));

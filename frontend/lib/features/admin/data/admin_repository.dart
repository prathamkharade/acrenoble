import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/pagination/paged.dart';

/// Platform admin panel API (backend: internal/orgs/admin.go, plans.go,
/// internal/catalog, internal/refdata/admin.go). Staff-only, online-only.
class AdminOrg {
  const AdminOrg(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get code => json['code'] as String;
  String get name => json['name'] as String;
  String get status => json['status'] as String;
  String? get planId => json['plan_id'] as String?;
  int get members => json['members'] as int? ?? 0;
  int get version => json['version'] as int;
  DateTime? get planExpiresAt => DateTime.tryParse(json['plan_expires_at'] as String? ?? '');
}

class Plan {
  const Plan(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get code => json['code'] as String;
  String get name => json['name'] as String;
  int? get maxMembers => json['max_members'] as int?;
  int? get maxPlants => json['max_plants'] as int?;
  num? get maxAreaM2 => json['max_area_m2'] as num?;
  int? get storageMb => json['storage_mb'] as int?;
  int get orgs => json['orgs'] as int? ?? 0;
  bool get active => json['active'] as bool? ?? true;
  int get version => json['version'] as int;
}

class CatalogItem {
  const CatalogItem(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get kind => json['kind'] as String;
  String get name => json['name'] as String;
  String get brand => json['brand'] as String? ?? '';
  String get status => json['status'] as String;
  String get regStatus => json['reg_status'] as String? ?? 'unknown';
  Map<String, dynamic> get attrs => (json['attrs'] as Map?)?.cast<String, dynamic>() ?? const {};
  bool get fromFarm => json['origin_org_id'] != null;
  int get version => json['version'] as int;
}

class LookupValue {
  const LookupValue(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String;
  String get code => json['code'] as String;
  Map<String, String> get labels => (json['labels'] as Map).map((k, v) => MapEntry(k as String, v as String));
  String label(String lang) => labels[lang] ?? labels['en'] ?? code;
  bool get active => json['active'] as bool? ?? true;
  String? get mergedInto => json['merged_into'] as String?;
}

class AdminRepository {
  AdminRepository(this._dio);
  final Dio _dio;

  Future<Map<String, dynamic>> _get(String path, [Map<String, dynamic>? q]) async =>
      (await _dio.get<Map<String, dynamic>>(path, queryParameters: q)).data!;
  Future<Map<String, dynamic>> _post(String path, [Object? body]) async =>
      (await _dio.post<Map<String, dynamic>>(path, data: body)).data!;
  Future<Map<String, dynamic>> _patch(String path, Object body) async =>
      (await _dio.patch<Map<String, dynamic>>(path, data: body)).data!;

  // demo farm (store reviewers and sales demos): {enabled, code, built_at}; reset rebuilds it (super_admin)
  Future<Map<String, dynamic>> demoStatus() => _get('/v1/admin/demo');
  Future<Map<String, dynamic>> resetDemo() async => (await _dio.post<Map<String, dynamic>>(
    '/v1/admin/demo/reset',
    options: Options(receiveTimeout: const Duration(minutes: 3)),
  )).data!;

  // legal pages (privacy policy, terms): operator details; GET is {values, version, missing, fields}
  Future<Map<String, dynamic>> legal() => _get('/v1/admin/legal');
  Future<Map<String, dynamic>> saveLegal(Map<String, String?> values, int version) async =>
      (await _dio.put<Map<String, dynamic>>('/v1/admin/legal', data: {'values': values, 'version': version})).data!;

  // farms
  Future<PageData<AdminOrg>> orgs(ListQuery q, String? cursor) async =>
      PageData.fromJson(await _get('/v1/admin/orgs', q.toParams(cursor)), AdminOrg.new);
  Future<Map<String, dynamic>> enrol(Map<String, dynamic> body) => _post('/v1/admin/orgs', body);
  Future<AdminOrg> updateOrg(AdminOrg o, Map<String, dynamic> changes) async =>
      AdminOrg(await _patch('/v1/admin/orgs/${o.id}', {...changes, 'version': o.version}));
  Future<List<Map<String, dynamic>>> owners(String orgId) async =>
      ((await _get('/v1/admin/orgs/$orgId/owners'))['items'] as List).cast<Map<String, dynamic>>();
  Future<String> resetOwnerPassword(String orgId, String userId) async =>
      (await _post('/v1/admin/orgs/$orgId/owners/$userId/reset-password'))['temporary_password'] as String;
  Future<List<Map<String, dynamic>>> states() async =>
      ((await _get('/v1/ref/regions', {'country': 'IN', 'level': 'state'}))['items'] as List).cast<Map<String, dynamic>>();

  // plans
  Future<List<Plan>> plans() async => ((await _get('/v1/admin/plans'))['items'] as List).map((e) => Plan((e as Map).cast())).toList();
  Future<Plan> savePlan(Plan? p, Map<String, dynamic> body) async => Plan(p == null
      ? await _post('/v1/admin/plans', body)
      : await _patch('/v1/admin/plans/${p.id}', {...body, 'version': p.version}));

  // catalogue
  Future<PageData<CatalogItem>> catalog(ListQuery q, String? cursor) async =>
      PageData.fromJson(await _get('/v1/admin/catalog', q.toParams(cursor)), CatalogItem.new);
  Future<CatalogItem> review(String id, String action, {String note = ''}) async =>
      CatalogItem(await _post('/v1/admin/catalog/$id/$action', {'note': note}));
  Future<CatalogItem> merge(String id, String into) async => CatalogItem(await _post('/v1/admin/catalog/$id/merge', {'into': into}));
  Future<CatalogItem> updateItem(CatalogItem x, Map<String, dynamic> body) async =>
      CatalogItem(await _patch('/v1/admin/catalog/${x.id}', {...body, 'version': x.version}));

  // lookups
  Future<List<Map<String, dynamic>>> lookupLists() async =>
      ((await _get('/v1/ref/lookups'))['items'] as List).cast<Map<String, dynamic>>();
  Future<List<LookupValue>> lookupValues(String key) async =>
      ((await _get('/v1/ref/lookups/$key'))['items'] as List).map((e) => LookupValue((e as Map).cast())).toList();
  Future<void> addLookupValue(String key, String code, Map<String, String> labels) =>
      _post('/v1/admin/lookups/$key/values', {'code': code, 'labels': labels});
  Future<void> updateLookupValue(String id, Map<String, dynamic> body) => _patch('/v1/admin/lookup-values/$id', body);
  Future<void> mergeLookupValue(String id, String into) => _post('/v1/admin/lookup-values/$id/merge', {'into': into});
}

final adminRepositoryProvider = Provider<AdminRepository>((ref) => AdminRepository(ref.watch(dioProvider)));

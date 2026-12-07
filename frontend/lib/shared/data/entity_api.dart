import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../core/network/api_client.dart';
import '../../core/network/api_exception.dart';
import '../../core/pagination/paged.dart';
import '../../core/storage/local_cache.dart';
import '../widgets/paged_list_view.dart';
import '../widgets/record_form.dart';

/// One API row kept as JSON (records, assets, sensors screens).
class ApiRow {
  ApiRow(this.json);
  final Map<String, dynamic> json;
  String get id => json['id'] as String? ?? '';
  int get version => json['version'] as int? ?? 1;
  String s(String key) => json[key]?.toString() ?? '';
}

/// Plain CRUD for org entities (`/v1/<path>`): list pages (first page cached offline), get, create with a
/// client id, PATCH with the row's version (409 conflict when stale), DELETE. Option loaders feed [FieldSpec]s.
class EntityApi {
  EntityApi(this._dio);
  final Dio _dio;

  /// [path] may carry fixed filters (`/v1/breakdowns?asset_id=…`).
  Future<PageData<ApiRow>> list(String path, ListQuery q, String? cursor) async {
    final u = Uri.parse(path);
    final key = '$path&${q.cacheKey}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        u.path,
        queryParameters: {...u.queryParameters, ...q.toParams(cursor)},
      );
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, ApiRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, ApiRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<Map<String, dynamic>> _call(String method, String path, [Object? body, Map<String, dynamic>? q]) async {
    try {
      final r = await _dio.request<dynamic>(path, data: body, queryParameters: q, options: Options(method: method));
      return r.data is Map ? (r.data as Map).cast<String, dynamic>() : const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<Map<String, dynamic>> get(String path, [Map<String, dynamic>? q]) => _call('GET', path, null, q);
  Future<Map<String, dynamic>> post(String path, Map<String, dynamic> body) => _call('POST', path, body);
  Future<Map<String, dynamic>> create(String path, Map<String, dynamic> body) =>
      _call('POST', path, {'id': const Uuid().v7(), ...body});
  Future<Map<String, dynamic>> patch(String path, int version, Map<String, dynamic> body) =>
      _call('PATCH', path, {...body, 'version': version});
  Future<Map<String, dynamic>> put(String path, Map<String, dynamic> body) => _call('PUT', path, body);
  Future<void> delete(String path) => _call('DELETE', path);

  /// `items` of a list endpoint as options (id, label); [label] picks the text.
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async {
    final u = Uri.parse(path);
    final key = 'opts:$path';
    Map<String, dynamic>? data;
    try {
      data = await get(u.path, {'limit': 200, ...u.queryParameters});
      await LocalCache.putJson(key, data);
    } catch (e) {
      data = LocalCache.getJson<Map<String, dynamic>>(key);
      if (data == null || !ApiException.from(e).isOffline) rethrow;
    }
    return [
      for (final x in (data['items'] as List? ?? const []).cast<Map<String, dynamic>>()) ('${x[id]}', label(x)),
    ];
  }

  Future<FieldOptions> lookups(String list, String lang) async {
    final key = 'lookups:$list';
    Map<String, dynamic>? data;
    try {
      data = await get('/v1/ref/lookups/$list');
      await LocalCache.putJson(key, data);
    } catch (e) {
      data = LocalCache.getJson<Map<String, dynamic>>(key);
      if (data == null || !ApiException.from(e).isOffline) rethrow;
    }
    return [
      for (final v in (data['items'] as List).cast<Map<String, dynamic>>())
        if (v['active'] != false && v['merged_into'] == null)
          ('${v['id']}', ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String),
    ];
  }

  /// Active members (`/v1/org/directory`).
  Future<FieldOptions> members() => options('/v1/org/directory', (m) => m['name'] as String? ?? '');
}

final entityApiProvider = Provider((ref) => EntityApi(ref.watch(dioProvider)));

class EntityListController extends PagedNotifier<ApiRow> {
  EntityListController(this.path);
  final String path;

  @override
  Future<PageData<ApiRow>> fetch(ListQuery query, String? cursor) => ref.read(entityApiProvider).list(path, query, cursor);
}

final entityListProvider = NotifierProvider.autoDispose.family<EntityListController, PagedState<ApiRow>, String>(
  EntityListController.new,
);

/// A paged list of `/v1/<path>` rows (pull to refresh, more on scroll).
class EntityList extends ConsumerWidget {
  const EntityList({super.key, required this.path, required this.empty, required this.item, this.header});
  final String path;
  final Widget empty;
  final Widget? header;
  final Widget Function(BuildContext, ApiRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(entityListProvider(path));
    final ctrl = ref.read(entityListProvider(path).notifier);
    return ContentWidth(
      child: PagedListView<ApiRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: header,
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}

/// Create (row == null) or edit/delete one `/v1/<base>` row through [showRecordForm]. Returns true when saved.
Future<bool> editEntity(
  BuildContext context,
  WidgetRef ref, {
  required String base,
  required String title,
  required List<FieldSpec> fields,
  ApiRow? row,
  Map<String, dynamic> fixed = const {},
  bool canDelete = false,
  String keyPrefix = 'form',
}) async {
  final body = await showRecordForm(
    context,
    title: title,
    fields: fields,
    initial: row?.json,
    canDelete: canDelete,
    keyPrefix: keyPrefix,
  );
  if (body == null || !context.mounted) return false;
  final api = ref.read(entityApiProvider);
  try {
    if (body['_delete'] == true) {
      await api.delete('$base/${row!.id}');
    } else if (row == null) {
      await api.create(base, {...fixed, ...body});
    } else {
      if (body.isEmpty) return false;
      await api.patch('$base/${row.id}', row.version, body);
    }
    return true;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
}

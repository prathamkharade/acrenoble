import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One row of items / purchases / parties / approvals (backend internal/stock, internal/approvals).
/// Kept as JSON so new columns need no client release. Amounts are absent when the role
/// lacks see_money.
class StockRow {
  StockRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  int get version => (json['version'] as num?)?.toInt() ?? 1;
  String get name => json['name'] as String? ?? '';
  String get status => json['status'] as String? ?? '';
  String get unit => json['unit'] as String? ?? '';
  num? get balance => json['balance'] as num?;
  bool get low => json['low'] == true;
  num? get total => json['total'] as num?;
}

class LookupOption {
  const LookupOption(this.id, this.label);
  final String id, label;
}

/// Network-first; the first page of each list is cached for offline reading (RULES §8).
/// Stock writes are online-only for now (issue/receive offline: see APP.md open TODOs).
class StockRepository {
  StockRepository(this._dio);
  final Dio _dio;

  Future<PageData<StockRow>> list(
    String path,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    final key = '$path?${q.cacheKey}&${extra.entries.map((e) => '${e.key}=${e.value}').join('&')}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: {...q.toParams(cursor), ...extra});
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, StockRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, StockRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<StockRow> _post(String path, [Map<String, dynamic>? body]) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>(path, data: body ?? const {});
      return StockRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<StockRow> createItem(Map<String, dynamic> body) => _post('/v1/items', body);
  Future<StockRow> receive(String purchaseId) => _post('/v1/purchases/$purchaseId/receive');
  Future<StockRow> submit(String purchaseId) => _post('/v1/purchases/$purchaseId/submit');
  Future<StockRow> decide(String approvalId, {required bool approve, String comment = ''}) =>
      _post('/v1/approvals/$approvalId/decide', {'decision': approve ? 'approve' : 'reject', 'comment': comment});

  Future<List<LookupOption>> categories(String lang) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/ref/lookups/item_category');
      return [
        for (final v in (r.data!['items'] as List).cast<Map<String, dynamic>>())
          if (v['active'] != false && v['merged_into'] == null)
            LookupOption(
              v['id'] as String,
              ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String,
            ),
      ];
    } catch (e) {
      throw ApiException.from(e);
    }
  }
}

final stockRepositoryProvider = Provider((ref) => StockRepository(ref.watch(dioProvider)));

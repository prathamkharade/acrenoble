import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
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
/// Manual stock moves (issue, return, adjust, damage, transfer) go through the [Outbox] so they
/// work offline; purchases, parties and approval rules are online.
class StockRepository {
  StockRepository(this._dio, {Outbox? outbox}) : _outbox = outbox;
  final Dio _dio;
  final Outbox? _outbox;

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

  Future<StockRow> _send(String method, String path, Map<String, dynamic> body) async {
    try {
      final r = await _dio.request<Map<String, dynamic>>(path, data: body, options: Options(method: method));
      return StockRow(r.data ?? const {});
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// One row, cached for offline reading.
  Future<StockRow> get(String path) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path);
      await LocalCache.putJson('row:$path', r.data);
      return StockRow(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('row:$path');
      if (ApiException.from(e).isOffline && cached != null) return StockRow(cached);
      throw ApiException.from(e);
    }
  }

  /// A manual stock move (offline-capable). Returns the item row, or null when queued.
  Future<StockRow?> move(Map<String, dynamic> body) async {
    final b = {...body};
    final outbox = _outbox;
    if (outbox == null) return _post('/v1/stock-moves', b);
    final res = await outbox.send('POST', '/v1/stock-moves', b);
    return res == null ? null : StockRow(res);
  }

  /// Places that can hold stock (any farm feature: store, shed, cold store…), cached offline.
  Future<List<LookupOption>> stores() async {
    final p = await list('/v1/features', const ListQuery(sort: 'name', limit: 100), null);
    return [for (final r in p.items) LookupOption(r.id, r.name)];
  }

  Future<List<LookupOption>> parties({String? kind}) async {
    final p = await list(
      '/v1/parties',
      ListQuery(sort: 'name', limit: 100, filters: {'kind': ?kind}),
      null,
    );
    return [for (final r in p.items) LookupOption(r.id, r.name)];
  }

  Future<StockRow> saveParty(String? id, Map<String, dynamic> body) =>
      id == null ? _post('/v1/parties', {'id': const Uuid().v7(), ...body}) : _send('PATCH', '/v1/parties/$id', body);
  Future<StockRow> savePurchase(String? id, Map<String, dynamic> body) =>
      id == null ? _post('/v1/purchases', {'id': const Uuid().v7(), ...body}) : _send('PATCH', '/v1/purchases/$id', body);
  Future<StockRow> cancelPurchase(String id) => _post('/v1/purchases/$id/cancel');
  Future<StockRow> saveRule(String? id, Map<String, dynamic> body) =>
      id == null ? _post('/v1/approval-rules', body) : _send('PATCH', '/v1/approval-rules/$id', body);
  Future<void> deleteRule(String id) async {
    try {
      await _dio.delete<void>('/v1/approval-rules/$id');
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Roles an approval rule can name as approver.
  Future<List<LookupOption>> roles() async {
    final p = await list('/v1/org/roles', const ListQuery(sort: 'name', limit: 100), null);
    return [for (final r in p.items) LookupOption(r.id, r.name)];
  }

  Future<StockRow> createItem(Map<String, dynamic> body) => _post('/v1/items', body);
  /// Receive goods (stock in) through the Outbox: works offline, replayed once. Null when queued.
  Future<StockRow?> receive(String purchaseId) async {
    final outbox = _outbox;
    if (outbox == null) return _post('/v1/purchases/$purchaseId/receive');
    try {
      final res = await outbox.send('POST', '/v1/purchases/$purchaseId/receive', const {});
      return res == null ? null : StockRow(res);
    } catch (e) {
      throw ApiException.from(e);
    }
  }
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

final stockRepositoryProvider = Provider(
  (ref) => StockRepository(ref.watch(dioProvider), outbox: ref.watch(outboxProvider)),
);


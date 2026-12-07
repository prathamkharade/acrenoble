import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One lot or sale (backend internal/money lots.go / sales.go), kept as JSON. Sale amounts are
/// absent when the role lacks see_money.
class HarvestRow {
  HarvestRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  String get code => json['code'] as String? ?? '';
  String get status => json['status'] as String? ?? '';
  String get unit => json['unit'] as String? ?? 'kg';
  num? get qty => json['qty'] as num?;
  num? get qtyLeft => json['qty_left'] as num?;
  num? get total => json['total'] as num?;
  bool get pending => json['_pending'] == true;
}

class HarvestOption {
  const HarvestOption(this.id, this.label);
  final String id, label;
}

/// Network-first lists (first page cached offline). Recording a lot and a new sale go through
/// the [Outbox] with a client id, so they work offline (RULES §8); the server checks what is left
/// on each lot when the sale arrives and refuses it if sold meanwhile (shown as a failed write).
/// Returns, complaints, lot moves/merges and trace are online.
class HarvestRepository {
  HarvestRepository(this._dio, this._outbox);
  final Dio _dio;
  final Outbox _outbox;

  Future<PageData<HarvestRow>> list(String path, ListQuery q, String? cursor) async {
    final key = '$path?${q.cacheKey}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: q.toParams(cursor));
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, HarvestRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, HarvestRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  /// Returns the server row, or null when queued offline.
  Future<HarvestRow?> recordLot(Map<String, dynamic> body) async {
    final res = await _outbox.send('POST', '/v1/lots', {
      'id': const Uuid().v7(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
      ...body,
    });
    return res == null ? null : HarvestRow(res);
  }

  /// Returns the server row, or null when queued offline.
  Future<HarvestRow?> createSale(Map<String, dynamic> body) async {
    final res = await _outbox.send('POST', '/v1/sales', {
      'id': const Uuid().v7(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
      ...body,
    });
    return res == null ? null : HarvestRow(res);
  }

  /// Online read of one row / object.
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: params);
      await LocalCache.putJson('row:$path', r.data);
      return r.data ?? const {};
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('row:$path');
      if (ApiException.from(e).isOffline && cached != null) return cached;
      throw ApiException.from(e);
    }
  }

  /// Online write (returns, complaints, cancel, lot moves and merges).
  Future<Map<String, dynamic>> sendJson(String method, String path, [Map<String, dynamic>? body]) async {
    try {
      final r = await _dio.request<Map<String, dynamic>>(path, data: body ?? const {}, options: Options(method: method));
      return r.data ?? const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<List<HarvestOption>> parties(String kind) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/parties',
        queryParameters: {'filter[kind]': kind, 'sort': 'name', 'limit': 100},
      );
      return [
        for (final p in (r.data!['items'] as List).cast<Map<String, dynamic>>())
          HarvestOption(p['id'] as String, p['name'] as String? ?? ''),
      ];
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Plants of one row of a plot (a row is at most a few hundred plants).
  Future<List<HarvestOption>> plantsInRow(String plotId, int row) async {
    final j = await getJson('/v1/plants', {'filter[plot_id]': plotId, 'filter[row_no]': row, 'limit': 100});
    return [
      for (final p in ((j['items'] as List?) ?? const []).cast<Map<String, dynamic>>())
        HarvestOption(p['id'] as String, p['code'] as String? ?? ''),
    ];
  }

  /// Places that can hold produce (farm features).
  Future<List<HarvestOption>> stores() async {
    final p = await list('/v1/features', const ListQuery(sort: 'name', limit: 100), null);
    return [for (final r in p.items) HarvestOption(r.id, r.json['name'] as String? ?? '')];
  }

  Future<Map<String, dynamic>> trace(String lotId) async {
    final key = 'trace:$lotId';
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/lots/$lotId/trace');
      await LocalCache.putJson(key, r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cached != null) return cached;
      throw ApiException.from(e);
    }
  }

  Future<List<HarvestOption>> grades(String lang) async {
    const key = 'lookups:grade';
    Map<String, dynamic>? data;
    try {
      data = (await _dio.get<Map<String, dynamic>>('/v1/ref/lookups/grade')).data;
      await LocalCache.putJson(key, data);
    } catch (e) {
      data = LocalCache.getJson<Map<String, dynamic>>(key);
      if (data == null || !ApiException.from(e).isOffline) throw ApiException.from(e);
    }
    return [
      for (final v in (data!['items'] as List).cast<Map<String, dynamic>>())
        if (v['active'] != false && v['merged_into'] == null)
          HarvestOption(
            v['id'] as String,
            ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String,
          ),
    ];
  }

  Future<List<HarvestOption>> buyers() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/parties',
        queryParameters: {'filter[kind]': 'buyer', 'sort': 'name', 'limit': 100},
      );
      return [
        for (final p in (r.data!['items'] as List).cast<Map<String, dynamic>>())
          HarvestOption(p['id'] as String, p['name'] as String? ?? ''),
      ];
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Lots with something left to sell.
  Future<List<HarvestRow>> sellableLots() async {
    final p = await list('/v1/lots', const ListQuery(sort: '-date', limit: 100), null);
    return p.items.where((r) => (r.qtyLeft ?? 0) > 0).toList();
  }
}

final harvestRepositoryProvider = Provider(
  (ref) => HarvestRepository(ref.watch(dioProvider), ref.watch(outboxProvider)),
);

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

/// Network-first lists (first page cached offline). Recording a lot goes through the [Outbox]
/// with a client id, so it works offline (RULES §8); sales and trace are online.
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

  Future<HarvestRow> createSale(Map<String, dynamic> body) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/sales', data: {'id': const Uuid().v7(), ...body});
      return HarvestRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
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

import 'dart:ui';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';
import '../domain/plot_grid.dart';

/// One row of farms/blocks/fields/plots/features (backend internal/structure).
/// Rows are kept as JSON so new columns need no client release.
class Node {
  Node(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  String get name => json['name'] as String? ?? '';
  String get code => json['code'] as String? ?? '';
  int get version => (json['version'] as num?)?.toInt() ?? 1;
  double? get areaM2 => ((json['area_m2'] ?? json['total_area_m2']) as num?)?.toDouble();
  String? get farmId => json['farm_id'] as String?;
  String? get blockId => json['block_id'] as String?;
  String? get fieldId => json['field_id'] as String?;
  String? get type => json['type'] as String?;
  String get colour => json['colour'] as String? ?? '';
  bool get deleted => json['deleted_at'] != null;

  /// Drawn shape in canvas units, or null when the map was never drawn (treemap fallback).
  List<Offset>? get shape {
    final s = json['shape'];
    if (s is! List || s.isEmpty) return null;
    return [for (final p in s) Offset((p[0] as num).toDouble(), (p[1] as num).toDouble())];
  }

  Node withShape(List<Offset>? pts) => Node({
    ...json,
    'shape': pts == null
        ? null
        : [
            for (final p in pts) [p.dx, p.dy],
          ],
  });
}

/// The map editor's document: a farm and everything under it the member can see.
class FarmLayout {
  FarmLayout({required this.farm, required this.blocks, required this.fields, required this.plots, required this.features});

  final Node farm;
  final List<Node> blocks, fields, plots, features;

  int get layoutVersion => (farm.json['layout_version'] as num?)?.toInt() ?? 1;
  Size get canvas {
    final c = (farm.json['canvas'] as Map?) ?? const {};
    return Size((c['w'] as num?)?.toDouble() ?? 1000, (c['h'] as num?)?.toDouble() ?? 1000);
  }

  double get grid => ((farm.json['canvas'] as Map?)?['grid'] as num?)?.toDouble() ?? 10;

  factory FarmLayout.fromJson(Map<String, dynamic> j) {
    List<Node> rows(String k) => [for (final r in (j[k] as List? ?? const [])) Node((r as Map).cast<String, dynamic>())];
    return FarmLayout(
      farm: Node((j['farm'] as Map).cast<String, dynamic>()),
      blocks: rows('blocks'),
      fields: rows('fields'),
      plots: rows('plots'),
      features: rows('features'),
    );
  }

  Map<String, dynamic> toJson() => {
    'farm': farm.json,
    'blocks': [for (final n in blocks) n.json],
    'fields': [for (final n in fields) n.json],
    'plots': [for (final n in plots) n.json],
    'features': [for (final n in features) n.json],
  };
}

/// Thrown when the server's layout is newer than the one edited (server wins).
class LayoutConflict implements Exception {
  LayoutConflict(this.current);
  final FarmLayout current;
}

/// Network-first with offline fallback: farms opened before can be read offline,
/// plant marking goes through the Outbox (RULES §8).
class FarmRepository {
  FarmRepository(this._dio, this._outbox);

  final Dio _dio;
  final Outbox _outbox;

  Future<PageData<Node>> listFarms(ListQuery q, String? cursor) async {
    final key = 'farms?${q.cacheKey}';
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/farms', queryParameters: q.toParams(cursor));
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, Node.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, Node.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<Node> create(String table, Map<String, dynamic> body) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/$table', data: body);
      return Node(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<Node> update(String table, String id, Map<String, dynamic> body) async {
    try {
      final r = await _dio.patch<Map<String, dynamic>>('/v1/$table/$id', data: body);
      return Node(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> delete(String table, String id) async {
    try {
      await _dio.delete<void>('/v1/$table/$id');
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<FarmLayout> layout(String farmId) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/farms/$farmId/layout');
      await LocalCache.putJson('layout:$farmId', r.data);
      return FarmLayout.fromJson(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('layout:$farmId');
      if (cached != null && ApiException.from(e).isOffline) return FarmLayout.fromJson(cached);
      throw ApiException.from(e);
    }
  }

  /// Saves shapes; a stale layout_version throws [LayoutConflict] with the server's copy.
  Future<FarmLayout> saveLayout(String farmId, int layoutVersion, List<({String kind, Node node})> changed, {Size? canvas, double? grid}) async {
    try {
      final r = await _dio.put<Map<String, dynamic>>(
        '/v1/farms/$farmId/layout',
        data: {
          'layout_version': layoutVersion,
          if (canvas != null) 'canvas': {'w': canvas.width, 'h': canvas.height, 'grid': grid ?? 10},
          'items': [
            for (final c in changed) {'kind': c.kind, 'id': c.node.id, 'shape': c.node.json['shape'], if (c.kind == 'blocks') 'colour': c.node.colour},
          ],
        },
      );
      await LocalCache.putJson('layout:$farmId', r.data);
      return FarmLayout.fromJson(r.data!);
    } catch (e) {
      final err = ApiException.from(e);
      final cur = err.body?['current'];
      if (err.isConflict && cur is Map) throw LayoutConflict(FarmLayout.fromJson(cur.cast<String, dynamic>()));
      throw err;
    }
  }

  Future<void> generateGrid(String plotId, Map<String, dynamic> body) async {
    try {
      await _dio.post<void>('/v1/plots/$plotId/grid', data: body);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Packed plants with ETag revalidation; offline → last copy.
  Future<PackedGrid> plants(String plotId) async {
    final key = 'plants:$plotId';
    final cached = LocalCache.getJson<Map<String, dynamic>>(key);
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/plots/$plotId/plants',
        options: Options(headers: {if (cached?['etag'] != null) 'If-None-Match': cached!['etag']}, validateStatus: (s) => s != null && (s < 300 || s == 304)),
      );
      if (r.statusCode == 304 && cached != null) return PackedGrid.fromJson((cached['body'] as Map).cast<String, dynamic>());
      await LocalCache.putJson(key, {'etag': r.headers.value('etag'), 'body': r.data});
      return PackedGrid.fromJson(r.data!);
    } catch (e) {
      if (cached != null && ApiException.from(e).isOffline) return PackedGrid.fromJson((cached['body'] as Map).cast<String, dynamic>());
      throw ApiException.from(e);
    }
  }

  /// Bulk mark via the Outbox: works offline, replayed once with its Idempotency-Key.
  /// Returns false when queued.
  Future<bool> bulk(String plotId, List<String> ids, String action, {String? blockedReason, String? varietyId, String? plantedOn}) async {
    final res = await _outbox.send('POST', '/v1/plots/$plotId/plants/bulk', {
      'ids': ids,
      'action': action,
      'blocked_reason': ?blockedReason,
      'variety_id': ?varietyId,
      'planted_on': ?plantedOn,
      'device_time': DateTime.now().toUtc().toIso8601String(),
    });
    return res != null;
  }

  Future<Map<String, dynamic>> plant(String id) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/plants/$id');
      return r.data!;
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// What the grid colours by: yield this year and days since the last done task (GET /v1/plots/:id/plant-stats).
  Future<Map<String, dynamic>> plantStats(String plotId) => _get('/v1/plots/$plotId/plant-stats');

  /// Plant page: timeline + yield by season (GET /v1/insights/plants/:id).
  Future<Map<String, dynamic>> plantPage(String id) => _get('/v1/insights/plants/$id');

  /// Yield of one plant over the last five years (GET /v1/insights/yoy?level=plant).
  Future<Map<String, dynamic>> plantYoY(String id) => _get('/v1/insights/yoy', {'level': 'plant', 'id': id});

  /// Names of catalogue varieties the org can see (cached for offline use), id → name.
  Future<Map<String, String>> varietyNames() async {
    const key = 'catalog:variety';
    Map<String, String> names(Map<String, dynamic> d) => {
      for (final x in (d['items'] as List)) (x as Map)['id'] as String: x['name'] as String? ?? '',
    };
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/catalog',
        queryParameters: {'filter[kind]': 'variety', 'sort': 'name', 'limit': 100},
      );
      await LocalCache.putJson(key, r.data);
      return names(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (cached != null) return names(cached);
      throw ApiException.from(e);
    }
  }

  /// Catalogue rows of one kind (crop, variety…), for pickers; cached for offline use.
  Future<List<Map<String, dynamic>>> catalog(String kind) async {
    final key = 'catalog:list:$kind';
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/catalog',
        queryParameters: {'filter[kind]': kind, 'sort': 'name', 'limit': 100},
      );
      await LocalCache.putJson(key, r.data);
      return [for (final x in (r.data!['items'] as List)) (x as Map).cast<String, dynamic>()];
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (cached != null) return [for (final x in (cached['items'] as List)) (x as Map).cast<String, dynamic>()];
      throw ApiException.from(e);
    }
  }

  Future<Map<String, dynamic>> _get(String path, [Map<String, dynamic>? q]) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: q);
      return r.data!;
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Lookup values for a list (field status, soil, feature types…), cached by refdata's ETag.
  Future<List<Map<String, dynamic>>> lookups(String key) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/ref/lookups/$key');
      await LocalCache.putJson('lookups:$key', r.data);
      return [for (final x in (r.data!['items'] as List)) (x as Map).cast<String, dynamic>()];
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('lookups:$key');
      if (cached != null) return [for (final x in (cached['items'] as List)) (x as Map).cast<String, dynamic>()];
      throw ApiException.from(e);
    }
  }

  /// Crop-protection products the org can use (approved or its own), banned ones left out.
  /// Cached so a spray can be recorded offline.
  Future<List<Map<String, dynamic>>> chemProducts() async {
    const key = 'catalog:chem';
    List<Map<String, dynamic>> rows(Map<String, dynamic> d) => [
      for (final x in (d['items'] as List))
        if ((x as Map)['reg_status'] != 'banned') x.cast<String, dynamic>(),
    ];
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        '/v1/catalog',
        queryParameters: {'filter[kind][in]': 'pesticide,fungicide,herbicide,bio_input', 'sort': 'name', 'limit': 100},
      );
      await LocalCache.putJson(key, r.data);
      return rows(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (cached != null) return rows(cached);
      throw ApiException.from(e);
    }
  }

  /// Delta sync of structure rows (GET /v1/sync): keeps the farm list readable offline.
  Future<int> sync() async {
    final since = LocalCache.getJson<String>('sync:since');
    final r = await _dio.get<Map<String, dynamic>>('/v1/sync', queryParameters: {'since': ?since});
    final data = r.data!;
    final store = (LocalCache.getJson<Map<String, dynamic>>('sync:rows') ?? {}).map((k, v) => MapEntry(k, (v as Map).cast<String, dynamic>()));
    var n = 0;
    for (final t in const ['farms', 'blocks', 'fields', 'plots', 'features']) {
      final rows = store.putIfAbsent(t, () => <String, dynamic>{});
      for (final row in (data[t] as List? ?? const [])) {
        final m = (row as Map).cast<String, dynamic>();
        if (m['deleted_at'] != null) {
          rows.remove(m['id']);
        } else {
          rows[m['id'] as String] = m;
        }
        n++;
      }
    }
    await LocalCache.putJson('sync:rows', store);
    await LocalCache.putJson('sync:since', data['next_since']);
    return n;
  }
}

final farmRepositoryProvider = Provider((ref) => FarmRepository(ref.watch(dioProvider), ref.watch(outboxProvider)));

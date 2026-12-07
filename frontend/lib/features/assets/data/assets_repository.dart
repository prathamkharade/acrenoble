import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One asset or meter (backend internal/assets), kept as JSON.
class AssetRow {
  AssetRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  String get name => json['name'] as String? ?? '';
  int get version => json['version'] as int? ?? 1;
  bool get pending => json['_pending'] == true;
}

class AssetOption {
  const AssetOption(this.id, this.label);
  final String id, label;
}

/// Network-first lists with the first page cached offline. Readings, manual weather, hour logs and
/// breakdowns go through the [Outbox] (offline, RULES §8); asset create and device commands are online.
class AssetsRepository {
  AssetsRepository(this._dio, this._outbox);
  final Dio _dio;
  final Outbox _outbox;

  Future<PageData<AssetRow>> list(String path, ListQuery q, String? cursor) async {
    final key = '$path?${q.cacheKey}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: q.toParams(cursor));
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, AssetRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, AssetRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<Map<String, dynamic>> _call(String method, String path, Map<String, dynamic> body) async {
    try {
      final r = await _dio.request<Map<String, dynamic>>(
        path,
        data: body,
        options: Options(method: method),
      );
      return r.data ?? const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> createAsset(Map<String, dynamic> body) =>
      _call('POST', '/v1/assets', {'id': const Uuid().v7(), ...body});

  Future<bool> _queued(String method, String path, Map<String, dynamic> body) async {
    try {
      return await _outbox.send(method, path, body) != null;
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Through the Outbox (M10c-B10). Returns false when queued offline.
  Future<bool> logHours(AssetRow a, num hours) =>
      _queued('PATCH', '/v1/assets/${a.id}', {'hour_meter': hours, 'version': a.version});

  /// Through the Outbox with a client id (M10c-B10). Returns false when queued offline.
  Future<bool> reportBreakdown(String assetId, String description, bool stopped) => _queued('POST', '/v1/breakdowns', {
    'id': const Uuid().v7(),
    'asset_id': assetId,
    'description': description,
    'severity': stopped ? 'stopped' : 'normal',
    'create_task': true,
  });

  /// Returns false when queued offline.
  Future<bool> addReading(String meterId, num value) async {
    final now = DateTime.now().toUtc().toIso8601String();
    final res = await _outbox.send('POST', '/v1/readings', {
      'id': const Uuid().v7(),
      'meter_id': meterId,
      'value': value,
      'ts': now,
      'device_time': now,
    });
    return res != null;
  }

  /// Active sensor models (catalogue) as (id, "vendor model").
  Future<List<AssetOption>> sensorModels() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/sensor-models');
      return [
        for (final m in (r.data!['items'] as List).cast<Map<String, dynamic>>())
          AssetOption(m['id'] as String, '${m['vendor']} · ${m['model']}'),
      ];
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Registers a device; the answer carries its token once (`token`).
  Future<Map<String, dynamic>> createDevice(String modelId, String extId, String name) =>
      _call('POST', '/v1/devices', {'id': const Uuid().v7(), 'model_id': modelId, 'ext_id': extId, 'name': name});

  /// Valve/pump controller (M10b): its commands, interlock checks right now and recent commands.
  /// Commands are never queued offline: a pump must not start minutes after the tap.
  Future<Map<String, dynamic>> deviceCommands(String deviceId) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/devices/$deviceId/commands');
      return r.data!;
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Step 1: request (interlocks checked; 409 interlock_blocked when refused). Answer: the pending command.
  Future<Map<String, dynamic>> requestCommand(String deviceId, String command, int? minutes) =>
      _call('POST', '/v1/devices/$deviceId/commands', {'command': command, 'minutes': ?minutes});

  /// Step 2: the manual confirm (within 5 minutes).
  Future<Map<String, dynamic>> confirmCommand(String id) => _call('POST', '/v1/commands/$id/confirm', const {});

  Future<void> cancelCommand(String id) => _call('POST', '/v1/commands/$id/cancel', const {});

  Future<Map<String, dynamic>> weather() async {
    const key = 'weather:default';
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/weather');
      await LocalCache.putJson(key, r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cached != null) return cached;
      throw ApiException.from(e);
    }
  }

  Future<bool> addWeather(Map<String, dynamic> body) async {
    final res = await _outbox.send('POST', '/v1/weather', {
      'id': const Uuid().v7(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
      ...body,
    });
    return res != null;
  }

  Future<List<AssetOption>> lookups(String list, String lang) async {
    final key = 'lookups:$list';
    Map<String, dynamic>? data;
    try {
      data = (await _dio.get<Map<String, dynamic>>('/v1/ref/lookups/$list')).data;
      await LocalCache.putJson(key, data);
    } catch (e) {
      data = LocalCache.getJson<Map<String, dynamic>>(key);
      if (data == null || !ApiException.from(e).isOffline) throw ApiException.from(e);
    }
    return [
      for (final v in (data!['items'] as List).cast<Map<String, dynamic>>())
        if (v['active'] != false && v['merged_into'] == null)
          AssetOption(
            v['id'] as String,
            ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String,
          ),
    ];
  }
}

final assetsRepositoryProvider = Provider((ref) => AssetsRepository(ref.watch(dioProvider), ref.watch(outboxProvider)));

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/storage/local_cache.dart';

typedef Json = Map<String, dynamic>;

/// Trips (backend internal/money/trips.go, M13-B4): vehicle runs with loads, cold-chain readings and delivery
/// proof. Create, depart, deliver and typed readings go through the [Outbox] (a driver on the road is often
/// offline; client ids make a replay harmless). Edits, loads and cancel are online. Single trips are cached.
class TripsRepository {
  TripsRepository(this._dio, {Outbox? outbox}) : _outbox = outbox;
  final Dio _dio;
  final Outbox? _outbox;

  Future<T> _call<T>(Future<T> Function() f) async {
    try {
      return await f();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// One trip, cached for offline reading; the cached copy carries `_offline: true`.
  Future<Json> get(String id) async {
    final path = '/v1/trips/$id';
    try {
      final r = await _dio.get<Json>(path);
      await LocalCache.putJson('row:$path', r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Json>('row:$path');
      if (ApiException.from(e).isOffline && cached != null) return {...cached, '_offline': true};
      throw ApiException.from(e);
    }
  }

  Future<Json?> _queued(String method, String path, Json body) async {
    final outbox = _outbox;
    if (outbox == null) return _call(() async => (await _dio.post<Json>(path, data: body)).data!);
    try {
      return await outbox.send(method, path, body);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<Json> _post(String path, [Json? body]) =>
      _call(() async => (await _dio.post<Json>(path, data: body ?? const {})).data!);

  /// New trip (through the Outbox: null when queued) with its client [id].
  Future<Json?> create(String id, Json body) => _queued('POST', '/v1/trips', {'id': id, ...body});
  Future<Json> update(String id, Json body) =>
      _call(() async => (await _dio.patch<Json>('/v1/trips/$id', data: body)).data!);
  Future<void> delete(String id) => _call(() => _dio.delete<void>('/v1/trips/$id'));

  Future<Json?> depart(String id, Json body) => _queued('POST', '/v1/trips/$id/depart', body);
  Future<Json?> deliver(String id, Json body) => _queued('POST', '/v1/trips/$id/deliver', body);
  Future<Json> cancel(String id) => _post('/v1/trips/$id/cancel');

  Future<Json> addLoad(String id, Json body) => _post('/v1/trips/$id/loads', body);
  Future<Json> removeLoad(String id, String loadId) =>
      _call(() async => (await _dio.delete<Json>('/v1/trips/$id/loads/$loadId')).data!);

  /// A typed cargo temperature (Outbox; null when queued).
  Future<Json?> addReading(String id, num value) => _queued('POST', '/v1/trips/$id/readings', {
    'id': const Uuid().v7(),
    'value': value,
    'ts': DateTime.now().toUtc().toIso8601String(),
    'device_time': DateTime.now().toUtc().toIso8601String(),
  });

  Future<List<Json>> readings(String id) => _call(() async {
    final r = await _dio.get<Json>('/v1/trips/$id/readings');
    return ((r.data!['items'] as List?) ?? const []).cast<Json>();
  });

  /// Pick lists for the forms (first page each).
  Future<List<Json>> options(String path, [Map<String, dynamic> query = const {}]) => _call(() async {
    final r = await _dio.get<Json>(path, queryParameters: {'limit': 100, ...query});
    return ((r.data!['items'] as List?) ?? const []).cast<Json>();
  });

  /// Moves a logger device onto the trip (PATCH /v1/devices/:id).
  Future<void> placeDevice(String deviceId, String tripId, int version) => _call(
    () => _dio.patch<void>(
      '/v1/devices/$deviceId',
      data: {'target_type': 'trip', 'target_id': tripId, 'version': version},
    ),
  );

  Future<Json> sale(String id) => _call(() async => (await _dio.get<Json>('/v1/sales/$id')).data!);
}

final tripsRepositoryProvider = Provider(
  (ref) => TripsRepository(ref.watch(dioProvider), outbox: ref.watch(outboxProvider)),
);

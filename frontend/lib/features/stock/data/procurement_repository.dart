import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/storage/local_cache.dart';

typedef Json = Map<String, dynamic>;

/// Procurement (backend internal/stock procurement.go + receipts.go, M13-B3): purchase requests, RFQs with their
/// quotes and comparison, award → purchase order, goods receipts (through the [Outbox]: a store can receive
/// offline) and vendor reviews. Single rows are cached for offline reading.
class ProcurementRepository {
  ProcurementRepository(this._dio, {Outbox? outbox}) : _outbox = outbox;
  final Dio _dio;
  final Outbox? _outbox;

  Future<T> _call<T>(Future<T> Function() f) async {
    try {
      return await f();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// One row (request, RFQ or purchase), cached for offline reading; the cached copy carries `_offline: true`.
  Future<Json> get(String path) async {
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

  Future<Json> _post(String path, [Json? body]) =>
      _call(() async => (await _dio.post<Json>(path, data: body ?? const {})).data!);
  Future<Json> _patch(String path, Json body) => _call(() async => (await _dio.patch<Json>(path, data: body)).data!);

  // requests
  Future<Json> saveRequest(String? id, Json body) => id == null
      ? _post('/v1/purchase-requests', {'id': const Uuid().v7(), ...body})
      : _patch('/v1/purchase-requests/$id', body);
  Future<Json> cancelRequest(String id) => _post('/v1/purchase-requests/$id/cancel');
  Future<void> deleteRequest(String id) => _call(() => _dio.delete<void>('/v1/purchase-requests/$id'));

  // RFQs and quotes (the quote calls return the whole RFQ with its comparison)
  Future<Json> saveRFQ(String? id, Json body) =>
      id == null ? _post('/v1/rfqs', {'id': const Uuid().v7(), ...body}) : _patch('/v1/rfqs/$id', body);
  Future<Json> cancelRFQ(String id) => _post('/v1/rfqs/$id/cancel');
  Future<void> deleteRFQ(String id) => _call(() => _dio.delete<void>('/v1/rfqs/$id'));
  Future<Json> saveQuote(String? id, Json body) =>
      id == null ? _post('/v1/quotes', {'id': const Uuid().v7(), ...body}) : _patch('/v1/quotes/$id', body);
  Future<Json> deleteQuote(String id) => _call(() async => (await _dio.delete<Json>('/v1/quotes/$id')).data!);

  /// Award a quote (all its open lines, or [lines]); returns the new purchase (an order, or pending approval).
  Future<Json> award(String rfqId, String quoteId, {List<String> lines = const [], String reason = ''}) =>
      _post('/v1/rfqs/$rfqId/award', {
        'quote_id': quoteId,
        'purchase_id': const Uuid().v7(),
        if (lines.isNotEmpty) 'lines': lines,
        if (reason.isNotEmpty) 'reason': reason,
      });

  // purchase orders
  Future<Json> order(String purchaseId, {String? expectedOn}) =>
      _post('/v1/purchases/$purchaseId/order', {'expected_on': ?expectedOn});
  Future<Json> close(String purchaseId) => _post('/v1/purchases/$purchaseId/close');

  /// A goods receipt through the Outbox (works offline, replayed once; the client id makes a replay harmless).
  /// Null when queued.
  Future<Json?> receipt(String purchaseId, Json body) async {
    final b = {'id': const Uuid().v7(), ...body};
    final outbox = _outbox;
    if (outbox == null) return _post('/v1/purchases/$purchaseId/receipts', b);
    try {
      return await outbox.send('POST', '/v1/purchases/$purchaseId/receipts', b);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<Json> updateReview(String id, Json body) => _patch('/v1/vendor-reviews/$id', body);
}

final procurementRepositoryProvider = Provider(
  (ref) => ProcurementRepository(ref.watch(dioProvider), outbox: ref.watch(outboxProvider)),
);

/// One request / RFQ / purchase by API path (e.g. `/v1/rfqs/<id>`).
final procurementRowProvider = FutureProvider.autoDispose.family<Json, String>(
  (ref, path) => ref.read(procurementRepositoryProvider).get(path),
);

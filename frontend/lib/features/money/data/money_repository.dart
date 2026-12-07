import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One row of people / worker-ledger / attendance / expenses (backend internal/money).
/// Kept as JSON so new columns need no client release. Amounts are absent when the role
/// lacks see_money.
class MoneyRow {
  MoneyRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  int get version => (json['version'] as num?)?.toInt() ?? 1;
  String get name => json['name'] as String? ?? '';
  String get status => json['status'] as String? ?? '';
  String get kind => json['kind'] as String? ?? '';
  num? get amount => json['amount'] as num?;
  num? get balance => json['balance'] as num?;
  bool get pending => json['_pending'] == true;
}

class MoneyLookup {
  const MoneyLookup(this.id, this.label);
  final String id, label;
}

/// Network-first lists (first page cached for offline reading). Ledger entries, attendance
/// and expenses go through the [Outbox] with a client id, so they work offline (RULES §8);
/// adding a worker is online-only.
class MoneyRepository {
  MoneyRepository(this._dio, this._outbox);
  final Dio _dio;
  final Outbox _outbox;

  Future<PageData<MoneyRow>> list(String path, ListQuery q, String? cursor, {Map<String, String> extra = const {}}) async {
    final key = '$path?${q.cacheKey}&${extra.entries.map((e) => '${e.key}=${e.value}').join('&')}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: {...q.toParams(cursor), ...extra});
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, MoneyRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, MoneyRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<MoneyRow> get(String path) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path);
      await LocalCache.putJson('row:$path', r.data);
      return MoneyRow(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('row:$path');
      if (ApiException.from(e).isOffline && cached != null) return MoneyRow(cached);
      throw ApiException.from(e);
    }
  }

  Future<MoneyRow> addWorker(Map<String, dynamic> body) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/people', data: body);
      return MoneyRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<MoneyRow> updateWorker(String id, Map<String, dynamic> body) async {
    try {
      final r = await _dio.patch<Map<String, dynamic>>('/v1/people/$id', data: body);
      return MoneyRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Daily-wage worker: adds a `wage_earned` entry from attendance in [from]..[to] (online).
  Future<MoneyRow> computeWages(String personId, String from, String to) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/people/$personId/wages', data: {'from': from, 'to': to});
      return MoneyRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Offline-capable create: returns the server row, or null when queued.
  Future<MoneyRow?> _record(String method, String path, Map<String, dynamic> body, {bool clientId = true}) async {
    final b = {
      if (clientId) 'id': const Uuid().v7(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
      ...body,
    };
    final res = await _outbox.send(method, path, b);
    return res == null ? null : MoneyRow(res);
  }

  Future<MoneyRow?> ledgerEntry(Map<String, dynamic> body) => _record('POST', '/v1/worker-ledger', body);
  Future<MoneyRow?> expense(Map<String, dynamic> body) => _record('POST', '/v1/expenses', body);
  Future<MoneyRow?> attendanceDay(String date, List<Map<String, dynamic>> entries) =>
      _record('PUT', '/v1/attendance/day', {'date': date, 'entries': entries}, clientId: false);

  Future<MoneyRow> reverse(String entryId) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/worker-ledger/$entryId/reverse', data: const {});
      return MoneyRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Every attendance row of one day (a roster is at most a few hundred people).
  Future<Map<String, String>> attendanceOn(String date) async {
    final out = <String, String>{};
    String? cursor;
    do {
      final p = await list('/v1/attendance', ListQuery(filters: {'date': date}, sort: '-date', limit: 100), cursor);
      for (final r in p.items) {
        out[r.json['person_id'] as String] = r.status;
      }
      cursor = p.nextCursor;
    } while (cursor != null);
    return out;
  }

  /// Online JSON read (forms that need current open amounts).
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async {
    try {
      return (await _dio.get<Map<String, dynamic>>(path, queryParameters: params)).data ?? const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Offline-capable JSON write (payments, M10c-B10): the answer, or null when queued in the Outbox. The server
  /// re-checks the allocations against what is still open on replay; a refusal shows as "not synced".
  Future<Map<String, dynamic>?> sendOffline(String method, String path, Map<String, dynamic> body) async {
    try {
      return await _outbox.send(method, path, body);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Online JSON write (budgets, wages, reversals).
  Future<Map<String, dynamic>> sendJson(String method, String path, [Map<String, dynamic>? body]) async {
    try {
      final r = await _dio.request<Map<String, dynamic>>(path, data: body, options: Options(method: method));
      return r.data ?? const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<List<MoneyLookup>> lookups(String list, String lang) async {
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
          MoneyLookup(v['id'] as String, ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String),
    ];
  }
}

final moneyRepositoryProvider = Provider(
  (ref) => MoneyRepository(ref.watch(dioProvider), ref.watch(outboxProvider)),
);

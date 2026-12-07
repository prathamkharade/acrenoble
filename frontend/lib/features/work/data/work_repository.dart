import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One row of activities / observations / crop batches / schedules (backend internal/work).
/// Kept as JSON so new columns need no client release.
class WorkRow {
  WorkRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  int get version => (json['version'] as num?)?.toInt() ?? 1;
  String get title => json['title'] as String? ?? json['name'] as String? ?? '';
  String get status => json['status'] as String? ?? '';
  String get priority => json['priority'] as String? ?? 'normal';
  String? get type => json['type'] as String?;
  String? get kind => json['kind'] as String?;
  DateTime? get dueAt => DateTime.tryParse(json['due_at'] as String? ?? '')?.toLocal();
  bool get overdue => json['overdue'] == true || (dueAt != null && isOpen && dueAt!.isBefore(DateTime.now()));
  bool get isOpen => const {'todo', 'in_progress', 'blocked'}.contains(status);

  /// Created on this device and not yet confirmed by the server.
  bool get pending => json['_pending'] == true;
}

class TodayData {
  const TodayData({
    required this.date,
    required this.overdue,
    required this.dueToday,
    this.openObservations,
    this.fromCache = false,
  });
  final String date;
  final List<WorkRow> overdue, dueToday;
  final int? openObservations;
  final bool fromCache;

  factory TodayData.fromJson(Map<String, dynamic> j, {bool fromCache = false}) {
    List<WorkRow> rows(String k) => [
      for (final r in (j[k] as List? ?? const [])) WorkRow((r as Map).cast<String, dynamic>()),
    ];
    return TodayData(
      date: j['date'] as String? ?? '',
      overdue: rows('overdue'),
      dueToday: rows('due_today'),
      openObservations: (j['open_observations'] as num?)?.toInt(),
      fromCache: fromCache,
    );
  }
}

/// Network-first with offline fallback (RULES §8). Records (activities, observations,
/// stage logs) are written through the [Outbox] with a client uuidv7 id, so a record
/// made offline is created exactly once when the network returns.
class WorkRepository {
  WorkRepository(this._dio, this._outbox);

  final Dio _dio;
  final Outbox _outbox;

  static String path(String table) => '/v1/${table.replaceAll('_', '-')}';

  Future<TodayData> today() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/today');
      await LocalCache.putJson('today', r.data);
      return TodayData.fromJson(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>('today');
      if (ApiException.from(e).isOffline && cached != null) return TodayData.fromJson(cached, fromCache: true);
      throw ApiException.from(e);
    }
  }

  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    final key = '$table?${q.cacheKey}&${extra.entries.map((e) => '${e.key}=${e.value}').join('&')}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path(table), queryParameters: {...q.toParams(cursor), ...extra});
      if (cursor == null) await LocalCache.putJson(key, r.data);
      final page = PageData.fromJson(r.data!, WorkRow.new);
      _forgetConfirmed(table, page.items);
      return cursor == null
          ? PageData([...localPending(table), ...page.items], nextCursor: page.nextCursor, hasMore: page.hasMore)
          : page;
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        final page = PageData.fromJson(cached, WorkRow.new, fromCache: true);
        return PageData([...localPending(table), ...page.items], fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  /// Records made offline that the server has not confirmed yet (shown with a "waiting to sync" badge).
  List<WorkRow> localPending(String table) => [
    for (final r in (LocalCache.getJson<List<dynamic>>('pending:$table') ?? const []))
      WorkRow({...(r as Map).cast<String, dynamic>(), '_pending': true}),
  ];

  void _forgetConfirmed(String table, List<WorkRow> server) {
    final local = localPending(table);
    if (local.isEmpty) return;
    final ids = {for (final s in server) s.id};
    final keep = [
      for (final l in local)
        if (!ids.contains(l.id) && _outbox.pending.value > 0) l.json..remove('_pending'),
    ];
    LocalCache.putJson('pending:$table', keep);
  }

  /// Creates a record with a client id. Returns the server row, or the local row
  /// (pending) when the write was queued offline.
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    final b = {'id': const Uuid().v7(), 'device_time': DateTime.now().toUtc().toIso8601String(), ...body};
    final res = await _outbox.send('POST', path(table), b);
    if (res != null) return WorkRow(res);
    final local = LocalCache.getJson<List<dynamic>>('pending:$table') ?? [];
    await LocalCache.putJson('pending:$table', [...local, b]);
    return WorkRow({...b, '_pending': true});
  }

  /// Status change (tick a task done) through the Outbox; version-checked by the server.
  Future<WorkRow?> update(String table, WorkRow row, Map<String, dynamic> changes) async {
    final res = await _outbox.send('PATCH', '${path(table)}/${row.id}', {
      ...changes,
      'version': row.version,
      'device_time': DateTime.now().toUtc().toIso8601String(),
    });
    return res == null ? null : WorkRow(res);
  }

  Future<WorkRow> create(String table, Map<String, dynamic> body) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>(path(table), data: body);
      return WorkRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// One row (task, observation, batch, schedule). Offline: the copy kept by [sync], or a pending local row.
  Future<WorkRow> get(String table, String id) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('${path(table)}/$id');
      return WorkRow(r.data!);
    } catch (e) {
      if (ApiException.from(e).isOffline) {
        final store = LocalCache.getJson<Map<String, dynamic>>('work-sync:rows') ?? const {};
        final row = ((store[table] as Map?) ?? const {})[id] as Map?;
        if (row != null) return WorkRow(row.cast<String, dynamic>());
        final local = localPending(table).where((r) => r.id == id).firstOrNull;
        if (local != null) return local;
      }
      throw ApiException.from(e);
    }
  }

  /// Rows of a child table under one parent (stage logs of a batch…), first 100.
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async {
    final key = 'children:$table?${filter.entries.map((e) => '${e.key}=${e.value}').join('&')}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(
        path(table),
        queryParameters: {for (final e in filter.entries) 'filter[${e.key}]': e.value, 'sort': sort, 'limit': 100},
      );
      await LocalCache.putJson(key, r.data);
      return [...localPending(table).where((p) => filter.entries.every((e) => '${p.json[e.key]}' == e.value)), ..._rows(r.data!)];
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cached != null) return _rows(cached);
      throw ApiException.from(e);
    }
  }

  static List<WorkRow> _rows(Map<String, dynamic> d) => [
    for (final x in (d['items'] as List? ?? const [])) WorkRow((x as Map).cast<String, dynamic>()),
  ];

  /// Online edit (version-checked); throws on conflict so the form can reload.
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
    try {
      final r = await _dio.patch<Map<String, dynamic>>('${path(table)}/${row.id}', data: {...changes, 'version': row.version});
      return WorkRow(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> delete(String table, String id) async {
    try {
      await _dio.delete<void>('${path(table)}/$id');
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Labour / machine / resource lines of a task (GET /v1/activity-lines/:id).
  Future<Map<String, dynamic>> lines(String activityId) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/activity-lines/$activityId');
      return r.data!;
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> addLine(String activityId, String kind, Map<String, dynamic> line) async {
    try {
      await _dio.post<void>('/v1/activity-lines/$activityId/$kind', data: line);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> deleteLine(String activityId, String kind, String lineId) async {
    try {
      await _dio.delete<void>('/v1/activity-lines/$activityId/$kind/$lineId');
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Org members to assign a task to (GET /v1/org/directory: names only), cached for offline use.
  Future<List<Map<String, dynamic>>> members() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/org/directory');
      final items = [for (final i in (r.data!['items'] as List? ?? const [])) (i as Map).cast<String, dynamic>()];
      await LocalCache.putJson('pick:directory', items);
      return items;
    } catch (e) {
      final cached = LocalCache.getJson<List<dynamic>>('pick:directory');
      if (cached != null) return [for (final i in cached) (i as Map).cast<String, dynamic>()];
      throw ApiException.from(e);
    }
  }

  /// Rows to pick from in "+ Record" lines (items, people, machines): the first 100, cached for offline use.
  Future<List<Map<String, dynamic>>> pickOptions(String path) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: {'limit': 100});
      final items = [for (final i in (r.data!['items'] as List? ?? const [])) (i as Map).cast<String, dynamic>()];
      await LocalCache.putJson('pick:$path', items);
      return items;
    } catch (e) {
      final cached = LocalCache.getJson<List<dynamic>>('pick:$path');
      if (ApiException.from(e).isOffline && cached != null) {
        return [for (final i in cached) (i as Map).cast<String, dynamic>()];
      }
      throw ApiException.from(e);
    }
  }

  /// Delta sync of work rows (GET /v1/work-sync) for offline reading.
  Future<void> sync() async {
    final since = LocalCache.getJson<String>('work-sync:since');
    final r = await _dio.get<Map<String, dynamic>>('/v1/work-sync', queryParameters: {'since': ?since});
    final data = r.data!;
    final store = (LocalCache.getJson<Map<String, dynamic>>('work-sync:rows') ?? {}).map(
      (k, v) => MapEntry(k, (v as Map).cast<String, dynamic>()),
    );
    for (final t in const ['crop_batches', 'batch_areas', 'stage_logs', 'schedules', 'activities', 'observations']) {
      final rows = store.putIfAbsent(t, () => <String, dynamic>{});
      for (final row in (data[t] as List? ?? const [])) {
        final m = (row as Map).cast<String, dynamic>();
        if (m['deleted_at'] != null) {
          rows.remove(m['id']);
        } else {
          rows[m['id'] as String] = m;
        }
      }
    }
    await LocalCache.putJson('work-sync:rows', store);
    await LocalCache.putJson('work-sync:since', data['next_since']);
  }
}

final workRepositoryProvider = Provider((ref) => WorkRepository(ref.watch(dioProvider), ref.watch(outboxProvider)));

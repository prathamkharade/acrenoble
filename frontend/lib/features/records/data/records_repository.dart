import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/offline/outbox.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

/// One record (backend internal/records), kept as JSON.
class RecordRow {
  RecordRow(this.json);
  final Map<String, dynamic> json;

  String get id => json['id'] as String;
  int get version => json['version'] as int? ?? 1;
  bool get pending => json['_pending'] == true;
  String s(String key) => json[key] as String? ?? '';
}

class RecordOption {
  const RecordOption(this.id, this.label);
  final String id, label;
}

/// Network-first lists with the first page cached offline (knowledge is read offline, RULES §8).
/// Incidents and waste go through the [Outbox] with a client id; absences and SOPs are online.
class RecordsRepository {
  RecordsRepository(this._dio, this._outbox);
  final Dio _dio;
  final Outbox _outbox;

  Future<PageData<RecordRow>> list(String path, ListQuery q, String? cursor) async {
    final key = '$path?${q.cacheKey}';
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: q.toParams(cursor));
      if (cursor == null) await LocalCache.putJson(key, r.data);
      return PageData.fromJson(r.data!, RecordRow.new);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cursor == null && cached != null) {
        return PageData.fromJson(cached, RecordRow.new, fromCache: true);
      }
      throw ApiException.from(e);
    }
  }

  Future<Map<String, dynamic>> _post(String path, Map<String, dynamic> body) async {
    try {
      final r = await _dio.post<Map<String, dynamic>>(path, data: {'id': const Uuid().v7(), ...body});
      return r.data ?? const {};
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Extreme-weather farm-days with no weather/flood incident yet (GET /v1/incident-suggestions).
  Future<List<Map<String, dynamic>>> incidentSuggestions() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/incident-suggestions', queryParameters: {'days': 14});
      return [for (final x in (r.data!['items'] as List? ?? const [])) (x as Map).cast<String, dynamic>()];
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  /// Returns the saved absence: cover_name and reassigned tell who took how many tasks.
  Future<Map<String, dynamic>> markAway(String userId, String from, String to) =>
      _post('/v1/absences', {'user_id': userId, 'from_date': from, 'to_date': to});

  /// Returns false when queued offline.
  Future<bool> addKnowledge(String kind, String title, String body) =>
      addOffline('/v1/knowledge', {'kind': kind, 'title': title, 'body': body});

  /// Returns false when queued offline.
  Future<bool> addOffline(String path, Map<String, dynamic> body) async {
    final res = await _outbox.send('POST', path, {
      'id': const Uuid().v7(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
      ...body,
    });
    return res != null;
  }

  /// Active members to pick from (`/v1/org/directory`: open to cover/assign roles without members.view).
  Future<List<RecordOption>> members() async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/org/directory');
      return [
        for (final m in (r.data!['items'] as List).cast<Map<String, dynamic>>())
          RecordOption(m['id'] as String, m['name'] as String? ?? ''),
      ];
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<List<RecordOption>> lookups(String list, String lang) async {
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
          RecordOption(
            v['id'] as String,
            ((v['labels'] as Map)[lang] ?? (v['labels'] as Map)['en'] ?? v['code']) as String,
          ),
    ];
  }
}

final recordsRepositoryProvider = Provider(
  (ref) => RecordsRepository(ref.watch(dioProvider), ref.watch(outboxProvider)),
);

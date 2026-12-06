import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';

/// Insights (backend internal/insights): the year's crop batches with their metrics (read from metric_facts),
/// the alerts inbox and global search. Summary and alerts are cached for offline reading; changes are online.
class InsightsRepository {
  InsightsRepository(this._dio);
  final Dio _dio;

  Future<Map<String, dynamic>> _cached(String key, String path, {Map<String, dynamic>? query}) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>(path, queryParameters: query);
      await LocalCache.putJson(key, r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (ApiException.from(e).isOffline && cached != null) return cached;
      throw ApiException.from(e);
    }
  }

  Future<List<Map<String, dynamic>>> summary() async =>
      ((await _cached('insights:summary', '/v1/insights/summary'))['items'] as List).cast<Map<String, dynamic>>();

  Future<List<Map<String, dynamic>>> recompute() async {
    try {
      final r = await _dio.post<Map<String, dynamic>>('/v1/insights/recompute');
      await LocalCache.putJson('insights:summary', r.data);
      return (r.data!['items'] as List).cast<Map<String, dynamic>>();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<List<Map<String, dynamic>>> alerts() async =>
      ((await _cached('insights:alerts', '/v1/alerts'))['items'] as List).cast<Map<String, dynamic>>();

  Future<void> setAlert(Map<String, dynamic> alert, String status) async {
    try {
      await _dio.patch<Map<String, dynamic>>(
        '/v1/alerts/${alert['id']}',
        data: {'status': status, 'version': alert['version']},
      );
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<List<Map<String, dynamic>>> search(String q) async {
    try {
      final r = await _dio.get<Map<String, dynamic>>('/v1/search', queryParameters: {'q': q});
      return (r.data!['items'] as List).cast<Map<String, dynamic>>();
    } catch (e) {
      throw ApiException.from(e);
    }
  }
}

final insightsRepositoryProvider = Provider((ref) => InsightsRepository(ref.watch(dioProvider)));

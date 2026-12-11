import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

typedef Json = Map<String, dynamic>;

/// The books (backend internal/ledger, M13-B1). Entries are posted by the server from every money record;
/// the app reads accounts, journals and reports, and writes only manual journals, accounts and periods
/// (online: the books must agree with the server). Reports keep the last copy for offline reading.
class LedgerRepository {
  LedgerRepository(this._dio);
  final Dio _dio;

  Future<T> _call<T>(Future<T> Function() f) async {
    try {
      return await f();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<Json> _get(String path, [Map<String, dynamic>? q]) async {
    final key = 'ledger:$path?${(q ?? const {}).entries.map((e) => '${e.key}=${e.value}').join('&')}';
    try {
      final r = await _dio.get<Json>(path, queryParameters: q);
      await LocalCache.putJson(key, r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Json>(key);
      if (ApiException.from(e).isOffline && cached != null) return {...cached, '_offline': true};
      throw ApiException.from(e);
    }
  }

  Future<List<Json>> accounts() async =>
      ((await _get('/v1/ledger/accounts'))['items'] as List).map((e) => (e as Map).cast<String, dynamic>()).toList();

  Future<Json> createAccount(Json body) =>
      _call(() async => (await _dio.post<Json>('/v1/ledger/accounts', data: body)).data!);

  Future<Json> updateAccount(String id, Json body) =>
      _call(() async => (await _dio.patch<Json>('/v1/ledger/accounts/$id', data: body)).data!);

  Future<void> deleteAccount(String id) => _call(() => _dio.delete<void>('/v1/ledger/accounts/$id'));

  Future<PageData<Json>> journals(ListQuery q, String? cursor) => _call(() async {
    final r = await _dio.get<Json>('/v1/ledger/journals', queryParameters: q.toParams(cursor));
    return PageData.fromJson(r.data!, (j) => j);
  });

  Future<Json> journal(String id) => _get('/v1/ledger/journals/$id');

  Future<Json> createJournal(Json body) =>
      _call(() async => (await _dio.post<Json>('/v1/ledger/journals', data: {'id': const Uuid().v7(), ...body})).data!);

  Future<Json> reverse(String id) =>
      _call(() async => (await _dio.post<Json>('/v1/ledger/journals/$id/reverse')).data!);

  Future<List<Json>> periods() async =>
      ((await _get('/v1/ledger/periods'))['items'] as List).map((e) => (e as Map).cast<String, dynamic>()).toList();

  Future<Json> createPeriod(Json body) =>
      _call(() async => (await _dio.post<Json>('/v1/ledger/periods', data: body)).data!);

  Future<Json> lockPeriod(String id, bool lock) =>
      _call(() async => (await _dio.post<Json>('/v1/ledger/periods/$id/${lock ? 'lock' : 'unlock'}')).data!);

  Future<void> deletePeriod(String id) => _call(() => _dio.delete<void>('/v1/ledger/periods/$id'));

  /// trial-balance, profit-loss, balance-sheet, cash-book or `account/<id>`.
  Future<Json> report(String name, {String? from, String? to}) =>
      _get('/v1/ledger/reports/$name', {'from': ?from, 'to': ?to});

  Future<List<int>> export(String format, String from, String to) => _call(() async {
    final r = await _dio.get<List<int>>(
      '/v1/ledger/export',
      queryParameters: {'format': format, 'from': from, 'to': to},
      options: Options(responseType: ResponseType.bytes),
    );
    return r.data!;
  });

  Future<int> backfill() =>
      _call(() async => ((await _dio.post<Json>('/v1/ledger/backfill')).data!['changed'] as num).toInt());
}

final ledgerRepositoryProvider = Provider((ref) => LedgerRepository(ref.watch(dioProvider)));

final ledgerAccountsProvider = FutureProvider.autoDispose<List<Json>>(
  (ref) => ref.read(ledgerRepositoryProvider).accounts(),
);

final ledgerPeriodsProvider = FutureProvider.autoDispose<List<Json>>(
  (ref) => ref.read(ledgerRepositoryProvider).periods(),
);

typedef ReportKey = ({String name, String? from, String? to});

final ledgerReportProvider = FutureProvider.autoDispose.family<Json, ReportKey>(
  (ref, k) => ref.read(ledgerRepositoryProvider).report(k.name, from: k.from, to: k.to),
);

/// Journal entries, newest first.
class JournalListController extends PagedNotifier<Json> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: '-date');

  @override
  Future<PageData<Json>> fetch(ListQuery query, String? cursor) =>
      ref.read(ledgerRepositoryProvider).journals(query, cursor);
}

final journalListProvider = NotifierProvider.autoDispose<JournalListController, PagedState<Json>>(
  JournalListController.new,
);

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../core/storage/local_cache.dart';

typedef Json = Map<String, dynamic>;

/// Loans and finance records (backend internal/money loans.go + finance.go, M13-B2). A loan's schedule is
/// derived on the server; money moves only through payments allocated to the loan (in = disbursement,
/// out = repayment, optionally a prepayment). Writes are online (the schedule and the books must agree with
/// the server); a loan's last copy is kept for offline reading.
class LoansRepository {
  LoansRepository(this._dio);
  final Dio _dio;

  Future<T> _call<T>(Future<T> Function() f) async {
    try {
      return await f();
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<PageData<Json>> loans(ListQuery q, String? cursor) => _call(() async {
    final r = await _dio.get<Json>('/v1/loans', queryParameters: q.toParams(cursor));
    return PageData.fromJson(r.data!, (j) => j);
  });

  Future<Json> loan(String id) async {
    final key = 'loan:$id';
    try {
      final r = await _dio.get<Json>('/v1/loans/$id');
      await LocalCache.putJson(key, r.data);
      return r.data!;
    } catch (e) {
      final cached = LocalCache.getJson<Json>(key);
      if (ApiException.from(e).isOffline && cached != null) return {...cached, '_offline': true};
      throw ApiException.from(e);
    }
  }

  Future<Json> createLoan(Json body) =>
      _call(() async => (await _dio.post<Json>('/v1/loans', data: {'id': const Uuid().v7(), ...body})).data!);

  Future<Json> updateLoan(String id, Json body) =>
      _call(() async => (await _dio.patch<Json>('/v1/loans/$id', data: body)).data!);

  Future<void> deleteLoan(String id) => _call(() => _dio.delete<void>('/v1/loans/$id'));

  Future<Json> preview(Json terms) =>
      _call(() async => (await _dio.post<Json>('/v1/loans/preview', data: terms)).data!);

  /// A payment allocated to the loan: `in` = money received from the lender, `out` = a repayment.
  Future<Json> loanPayment({
    required String loanId,
    required String lenderId,
    required String direction,
    required double amount,
    required String date,
    String? method,
    bool prepay = false,
    String reschedule = 'tenure',
  }) => _call(
    () async => (await _dio.post<Json>(
      '/v1/payments',
      data: {
        'id': const Uuid().v7(),
        'party_id': lenderId,
        'direction': direction,
        'amount': amount,
        'date': date,
        'method': ?method,
        'allocations': [
          {'loan_id': loanId, 'amount': amount, if (prepay) 'prepay': true, if (prepay) 'reschedule': reschedule},
        ],
      },
    )).data!,
  );

  /// The loan's payments (newest first).
  Future<List<Json>> payments(String lenderId, String loanId) => _call(() async {
    final r = await _dio.get<Json>('/v1/payments', queryParameters: {'filter[party_id]': lenderId, 'limit': 100});
    return ((r.data!['items'] as List?) ?? const [])
        .map((e) => (e as Map).cast<String, dynamic>())
        .where((p) => ((p['allocations'] as List?) ?? const []).any((a) => (a as Map)['loan_id'] == loanId))
        .toList();
  });

  Future<void> deletePayment(String id) => _call(() => _dio.delete<void>('/v1/payments/$id'));

  Future<List<Json>> parties(List<String> kinds) => _call(() async {
    final out = <Json>[];
    for (final k in kinds) {
      final r = await _dio.get<Json>('/v1/parties', queryParameters: {'filter[kind]': k, 'limit': 200, 'sort': 'name'});
      out.addAll(((r.data!['items'] as List?) ?? const []).map((e) => (e as Map).cast<String, dynamic>()));
    }
    return out;
  });

  Future<Json> createParty(String kind, String name) => _call(
    () async =>
        (await _dio.post<Json>('/v1/parties', data: {'id': const Uuid().v7(), 'kind': kind, 'name': name})).data!,
  );

  Future<PageData<Json>> finance(ListQuery q, String? cursor) => _call(() async {
    final r = await _dio.get<Json>('/v1/finance-records', queryParameters: q.toParams(cursor));
    return PageData.fromJson(r.data!, (j) => j);
  });

  Future<Json> createFinance(Json body) =>
      _call(() async => (await _dio.post<Json>('/v1/finance-records', data: {'id': const Uuid().v7(), ...body})).data!);

  Future<Json> updateFinance(String id, Json body) =>
      _call(() async => (await _dio.patch<Json>('/v1/finance-records/$id', data: body)).data!);

  Future<void> deleteFinance(String id) => _call(() => _dio.delete<void>('/v1/finance-records/$id'));
}

final loansRepositoryProvider = Provider((ref) => LoansRepository(ref.watch(dioProvider)));

/// Loans, newest start first.
class LoanListController extends PagedNotifier<Json> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: '-start_on');

  @override
  Future<PageData<Json>> fetch(ListQuery query, String? cursor) =>
      ref.read(loansRepositoryProvider).loans(query, cursor);
}

final loanListProvider = NotifierProvider.autoDispose<LoanListController, PagedState<Json>>(LoanListController.new);

/// Finance records, last changed first.
class FinanceListController extends PagedNotifier<Json> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: '-updated_at');

  @override
  Future<PageData<Json>> fetch(ListQuery query, String? cursor) =>
      ref.read(loansRepositoryProvider).finance(query, cursor);
}

final financeListProvider = NotifierProvider.autoDispose<FinanceListController, PagedState<Json>>(
  FinanceListController.new,
);

final loanProvider = FutureProvider.autoDispose.family<Json, String>(
  (ref, id) => ref.read(loansRepositoryProvider).loan(id),
);

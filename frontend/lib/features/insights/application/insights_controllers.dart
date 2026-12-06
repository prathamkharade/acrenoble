import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../data/insights_repository.dart';

/// This year's crop batches with their metrics (metric_facts). [recompute] refreshes facts and alerts now.
class InsightsSummaryController extends AsyncNotifier<List<Map<String, dynamic>>> {
  @override
  Future<List<Map<String, dynamic>>> build() => ref.read(insightsRepositoryProvider).summary();

  Future<void> recompute() async {
    state = await AsyncValue.guard(() => ref.read(insightsRepositoryProvider).recompute());
    ref.invalidate(alertsProvider);
  }
}

final insightsSummaryProvider =
    AsyncNotifierProvider.autoDispose<InsightsSummaryController, List<Map<String, dynamic>>>(
      InsightsSummaryController.new,
    );

/// Live alerts (open + seen), most severe first.
class AlertsController extends AsyncNotifier<List<Map<String, dynamic>>> {
  @override
  Future<List<Map<String, dynamic>>> build() => ref.read(insightsRepositoryProvider).alerts();

  Future<void> set(Map<String, dynamic> alert, String status) async {
    await ref.read(insightsRepositoryProvider).setAlert(alert, status);
    state = await AsyncValue.guard(() => ref.read(insightsRepositoryProvider).alerts());
  }
}

final alertsProvider = AsyncNotifierProvider.autoDispose<AlertsController, List<Map<String, dynamic>>>(
  AlertsController.new,
);

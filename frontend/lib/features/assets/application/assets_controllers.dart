import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/assets_repository.dart';

/// Assets (/v1/assets) or meters (/v1/meters), by name.
class AssetListController extends PagedNotifier<AssetRow> {
  AssetListController(this.path);
  final String path;

  @override
  ListQuery get initialQuery => const ListQuery(sort: 'name');

  @override
  Future<PageData<AssetRow>> fetch(ListQuery query, String? cursor) =>
      ref.read(assetsRepositoryProvider).list(path, query, cursor);
}

final assetListProvider = NotifierProvider.autoDispose.family<AssetListController, PagedState<AssetRow>, String>(
  AssetListController.new,
);

/// The default farm's weather: last 7 days (manual wins) + forecast.
class WeatherController extends AsyncNotifier<Map<String, dynamic>> {
  @override
  Future<Map<String, dynamic>> build() => ref.read(assetsRepositoryProvider).weather();

  Future<void> refresh() async {
    state = await AsyncValue.guard(() => ref.read(assetsRepositoryProvider).weather());
  }
}

final weatherProvider = AsyncNotifierProvider.autoDispose<WeatherController, Map<String, dynamic>>(
  WeatherController.new,
);

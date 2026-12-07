import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../network/api_client.dart';
import '../storage/local_cache.dart';
import 'org_format.dart';

/// One area unit from /v1/ref/units: [toBase] = m² per unit.
class AreaUnit {
  const AreaUnit(this.code, this.names, this.toBase);
  final String code;
  final Map<String, String> names;
  final double toBase;

  static const acre = AreaUnit('acre', {'en': 'Acre', 'hi': 'एकड़'}, 4046.8564224);

  String label(String lang) => names[lang] ?? names['en'] ?? code;

  /// Value typed in this unit → m² (what the API stores).
  double toM2(double v) => v * toBase;
  double fromM2(num m2) => m2 / toBase;
}

/// Area units allowed in the org's country (cached for offline use).
final areaUnitsProvider = FutureProvider<List<AreaUnit>>((ref) async {
  final country = (await ref.watch(orgFormatProvider.future)).country;
  final key = 'units:$country';
  Map<String, dynamic>? data;
  try {
    data =
        (await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/ref/units', queryParameters: {'country': country}))
            .data;
    await LocalCache.putJson(key, data);
  } catch (_) {
    data = LocalCache.getJson<Map<String, dynamic>>(key);
    if (data == null) return const [AreaUnit.acre];
  }
  return [
    for (final u in (data!['items'] as List).cast<Map<String, dynamic>>())
      if (u['kind'] == 'area')
        AreaUnit(u['code'] as String, {
          for (final e in ((u['names'] as Map?) ?? const {}).entries) e.key as String: e.value.toString(),
        }, (u['to_base'] as num).toDouble()),
  ];
});

/// The org's area unit (Settings → Farm settings); acre until it loads.
final orgAreaUnitProvider = Provider<AreaUnit>((ref) {
  final code = ref.watch(orgFormatProvider).value?.areaUnit ?? 'acre';
  final units = ref.watch(areaUnitsProvider).value ?? const [AreaUnit.acre];
  return units.firstWhere((u) => u.code == code, orElse: () => code == 'acre' ? AreaUnit.acre : units.first);
});

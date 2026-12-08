import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../work/data/work_repository.dart';
import 'feed.dart';

/// Herd and animal numbers (M12-B5, RULES §16): milk per day, lactation, days in milk, calving interval, conception
/// rate for an animal; milk per animal-day, laying %, mortality, FCR and feed cost per kg gained for a group. Each
/// empty number says why (the server's missing-data reasons). Offline: the last copy.

/// GET /v1/insights/animals/:id (last 30 days).
final animalNumbersProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(workRepositoryProvider).animalNumbers(id),
);

String _num(num v) => v == v.roundToDouble() ? v.toInt().toString() : v.toStringAsFixed(v.abs() < 10 ? 2 : 1);

/// The labels of the numbers this screen can show.
String numberLabel(AppLocalizations l, String key) => switch (key) {
  'milk_per_day' => l.milkPerDay,
  'lactation_yield' => l.lactationYield,
  'days_in_milk' => l.daysInMilk,
  'calving_interval' => l.calvingInterval,
  'conception_rate' => l.conceptionRate,
  'milk_per_animal_day' => l.milkPerAnimalDay,
  'eggs_per_hen_day' => l.eggsPerHenDay,
  'mortality_pct' => l.mortalityPct,
  'weight_gain' => l.weightGain,
  'fcr' => l.fcr,
  'feed_cost_per_kg_gain' => l.feedCostPerKgGain,
  _ => key,
};

String _unit(AppLocalizations l, String unit) => switch (unit) {
  'l' => ' l',
  'kg' => ' kg',
  '%' => ' %',
  'days' => ' ${l.daysUnit}',
  _ => '',
};

/// A card of numbers from one metrics response (`{metrics:[{key, value, unit, missing}]}`).
class NumbersCard extends StatelessWidget {
  const NumbersCard({super.key, required this.title, required this.keys, required this.data});
  final String title;
  final List<String> keys;
  final AsyncValue<Map<String, dynamic>> data;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context);
    // nothing of ours in the answer (an older server, or none of these numbers apply): no empty card
    final got = {for (final m in (data.value?['metrics'] as List? ?? const [])) if (m is Map) '${m['key']}'};
    if (data.hasValue && !keys.any(got.contains)) return const SizedBox.shrink();
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: data.when(
          loading: () => const LinearProgressIndicator(),
          error: (e, _) => Text(ApiException.from(e).message),
          data: (d) {
            final ms = {
              for (final m in (d['metrics'] as List? ?? const []).cast<Map<String, dynamic>>()) '${m['key']}': m,
            };
            final shown = [
              for (final k in keys)
                if (ms.containsKey(k)) k,
            ];
            final reasons = <String>{
              for (final k in shown)
                if (ms[k]!['value'] == null)
                  for (final r in (ms[k]!['missing'] as List? ?? const []).cast<Map<String, dynamic>>()) '${r['label'] ?? r['code']}',
            };
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(title, style: t.textTheme.titleSmall),
                const SizedBox(height: Tokens.sm),
                Wrap(
                  spacing: Tokens.md,
                  runSpacing: Tokens.sm,
                  children: [
                    for (final k in shown)
                      ConstrainedBox(
                        constraints: const BoxConstraints(minWidth: 96, maxWidth: 180),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(numberLabel(l, k), style: t.textTheme.labelMedium),
                            Text(
                              ms[k]!['value'] == null
                                  ? '—'
                                  : '${_num(ms[k]!['value'] as num)}${_unit(l, '${ms[k]!['unit']}')}',
                              key: Key('number-$k'),
                              style: t.textTheme.titleMedium,
                            ),
                          ],
                        ),
                      ),
                  ],
                ),
                for (final r in reasons)
                  Padding(
                    padding: const EdgeInsets.only(top: Tokens.xs),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(Icons.info_outline, size: 18, color: t.colorScheme.tertiary),
                        const SizedBox(width: Tokens.xs),
                        Expanded(child: Text(r, style: t.textTheme.bodyMedium)),
                      ],
                    ),
                  ),
              ],
            );
          },
        ),
      ),
    );
  }
}

/// An animal's numbers; milk and lactation only for females.
class AnimalNumbersCard extends ConsumerWidget {
  const AnimalNumbersCard({super.key, required this.animalId, required this.female});
  final String animalId;
  final bool female;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    if (!female) return const SizedBox.shrink();
    final l = AppLocalizations.of(context);
    return NumbersCard(
      key: const Key('animal-numbers'),
      title: l.animalNumbers,
      keys: const ['milk_per_day', 'lactation_yield', 'days_in_milk', 'calving_interval', 'conception_rate'],
      data: ref.watch(animalNumbersProvider(animalId)),
    );
  }
}

/// A group's numbers next to its feed cost: laying %, mortality, FCR for flocks; milk per animal-day and conception
/// rate for herds (last 30 days).
class HerdNumbersCard extends ConsumerWidget {
  const HerdNumbersCard({super.key, required this.groupId, this.flock = false});
  final String groupId;
  final bool flock;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    return NumbersCard(
      key: const Key('herd-numbers'),
      title: l.herdNumbers,
      keys: flock
          ? const ['eggs_per_hen_day', 'mortality_pct', 'weight_gain', 'fcr', 'feed_cost_per_kg_gain']
          : const ['milk_per_animal_day', 'conception_rate', 'mortality_pct', 'weight_gain', 'fcr'],
      data: ref.watch(groupFeedProvider(groupId)),
    );
  }
}

/// Livestock sensor models (collars, milk meters, barn climate) that can be put on an animal or a group.
const livestockModels = {'livestock_collar', 'milk_meter', 'barn_climate'};

/// Puts one of the org's livestock sensors (a collar, a milk meter) on this animal or group (PATCH the device's
/// target). Returns true when it moved.
Future<bool> attachSensor(
  BuildContext context,
  WidgetRef ref, {
  required String targetType,
  required String targetId,
}) async {
  final l = AppLocalizations.of(context);
  final api = ref.read(entityApiProvider);
  final List<Map<String, dynamic>> devices;
  try {
    final r = await api.get('/v1/devices', {'limit': 200});
    devices = [
      for (final d in (r['items'] as List? ?? const []).cast<Map<String, dynamic>>())
        if (livestockModels.contains((d['model'] as Map?)?['code'])) d,
    ];
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
  if (!context.mounted) return false;
  if (devices.isEmpty) {
    showError(context, l.noLivestockSensors);
    return false;
  }
  final picked = await showDialog<Map<String, dynamic>>(
    context: context,
    builder: (dc) => SimpleDialog(
      title: Text(l.attachSensor),
      children: [
        for (final d in devices)
          SimpleDialogOption(
            key: Key('attach-${d['id']}'),
            onPressed: () => Navigator.of(dc).pop(d),
            child: Row(
              children: [
                Icon(d['target_id'] == targetId ? Icons.check_circle : Icons.sensors, size: 20),
                const SizedBox(width: Tokens.sm),
                Expanded(child: Text('${d['name']}', overflow: TextOverflow.ellipsis)),
              ],
            ),
          ),
      ],
    ),
  );
  if (picked == null || !context.mounted) return false;
  try {
    await api.patch('/v1/devices/${picked['id']}', (picked['version'] as num).toInt(), {
      'target_type': targetType,
      'target_id': targetId,
    });
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.sensorAttached('${picked['name']}'))));
    }
    return true;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
}

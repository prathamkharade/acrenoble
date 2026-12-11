import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../l10n/gen/app_localizations.dart';
import '../../work/presentation/nursery_page.dart' show nurseryMoney;

/// Incident and weather-damage labels (backend internal/records/spec.go incidents, internal/money/impacts.go).

const incidentKinds = ['accident', 'theft', 'fire', 'flood', 'weather', 'spill', 'outbreak', 'power', 'other'];
const incidentSeverities = ['low', 'medium', 'high', 'critical'];
const weatherEvents = [
  'frost',
  'hail',
  'heat',
  'cold',
  'flood',
  'drought',
  'wind',
  'cyclone',
  'lightning',
  'heavy_rain',
];
const impactTargets = ['field', 'plot', 'crop_batch', 'animal_group', 'asset', 'feature'];
const lossUnits = ['kg', 'quintal', 't', 'pcs', 'l'];

String incidentKindLabel(AppLocalizations l, String k) => switch (k) {
  'accident' => l.incAccident,
  'theft' => l.incTheft,
  'fire' => l.incFire,
  'flood' => l.incFlood,
  'weather' => l.incWeather,
  'spill' => l.incSpill,
  'outbreak' => l.incOutbreak,
  'power' => l.incPower,
  _ => l.incOther,
};

String severityLabel(AppLocalizations l, String k) => switch (k) {
  'medium' => l.sevMedium,
  'high' => l.sevHigh,
  'critical' => l.sevCritical,
  _ => l.sevLow,
};

String eventLabel(AppLocalizations l, String k) => switch (k) {
  'frost' => l.dmg_ev_frost,
  'hail' => l.dmg_ev_hail,
  'heat' => l.dmg_ev_heat,
  'cold' => l.dmg_ev_cold,
  'flood' => l.dmg_ev_flood,
  'drought' => l.dmg_ev_drought,
  'wind' => l.dmg_ev_wind,
  'cyclone' => l.dmg_ev_cyclone,
  'lightning' => l.dmg_ev_lightning,
  _ => l.dmg_ev_heavy_rain,
};

String targetLabel(AppLocalizations l, String k) => switch (k) {
  'field' => l.dmg_t_field,
  'plot' => l.dmg_t_plot,
  'crop_batch' => l.dmg_t_crop_batch,
  'animal_group' => l.dmg_t_animal_group,
  'asset' => l.dmg_t_asset,
  _ => l.dmg_t_feature,
};

/// The weather event a suggested incident most likely was (suggestion reasons from /v1/incident-suggestions).
String? eventFromReasons(List<dynamic>? reasons) => switch (reasons?.firstOrNull) {
  'heavy_rain' => 'heavy_rain',
  'gale' => 'wind',
  'heat' => 'heat',
  'frost' => 'frost',
  _ => null,
};

String _n(Object? v) => v is num ? (v == v.roundToDouble() ? '${v.toInt()}' : v.toStringAsFixed(2)) : '';

/// One impact: what was hit, how much, the estimated loss (hidden by the server without see_money).
class ImpactTile extends ConsumerWidget {
  const ImpactTile({super.key, required this.impact, this.onDelete, this.showIncident = false});
  final Map<String, dynamic> impact;
  final VoidCallback? onDelete;
  final bool showIncident;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final x = impact;
    final hasLoss = x.containsKey('est_loss');
    return Card(
      child: ListTile(
        key: Key('damage-${x['target_type']}-${x['target_id']}'),
        leading: const Icon(Icons.grass_outlined),
        title: Text(
          [
            if (showIncident) ...[
              '${x['incident_date'] ?? ''}',
              if (x['incident_event'] != null) eventLabel(l, '${x['incident_event']}'),
            ],
            '${targetLabel(l, '${x['target_type']}')}: ${x['target_name'] ?? ''}',
          ].join(' · '),
          overflow: TextOverflow.ellipsis,
        ),
        subtitle: Text(
          [
            if (x['area_pct'] is num) l.dmg_area(_n(x['area_pct'])),
            if (x['qty_lost'] is num) l.dmg_lost(_n(x['qty_lost']), '${x['unit'] ?? ''}'),
            if (hasLoss && x['est_loss'] is num)
              '${nurseryMoney(ref, context, x['est_loss'] as num)}${x['est_source'] == 'sales' ? ' (${l.dmg_estSales})' : ''}',
            if (hasLoss && x['est_loss'] == null) l.dmg_noEstimate,
            if ('${x['notes'] ?? ''}'.isNotEmpty) '${x['notes']}',
          ].join(' · '),
          maxLines: 3,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: onDelete == null
            ? null
            : IconButton(
                key: Key('damage-remove-${x['id']}'),
                tooltip: l.delete,
                icon: const Icon(Icons.delete_outline),
                onPressed: onDelete,
              ),
      ),
    );
  }
}

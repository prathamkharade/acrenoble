import 'package:material_ui/material_ui.dart';

import '../../../l10n/gen/app_localizations.dart';
import '../data/work_repository.dart';

/// Chemical applications (RULES §2): an activity whose `chem.product_id` is set.
bool isSpray(WorkRow r) => (r.json['chem'] as Map?)?['product_id'] != null;

/// What to send to mark [r] done. A spray must confirm protective gear first (the server
/// refuses it otherwise); null = the user backed out.
Future<Map<String, dynamic>?> doneChanges(BuildContext context, WorkRow r) async {
  if (!isSpray(r)) return const {'status': 'done'};
  final l = AppLocalizations.of(context);
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => AlertDialog(
      icon: const Icon(Icons.health_and_safety_outlined),
      title: Text(l.ppeConfirm),
      content: Text(l.ppeBody),
      actions: [
        TextButton(onPressed: () => Navigator.of(c).pop(false), child: Text(l.cancel)),
        FilledButton(key: const Key('ppe-yes'), onPressed: () => Navigator.of(c).pop(true), child: Text(l.ppeYes)),
      ],
    ),
  );
  if (ok != true) return null;
  return {
    'status': 'done',
    'chem': {...(r.json['chem'] as Map).cast<String, dynamic>(), 'ppe_confirmed': true},
  };
}

/// "PHI 7 days · REI 24 h" from a catalogue product's label attrs.
String labelSummary(AppLocalizations l, Map<String, dynamic>? attrs) {
  if (attrs == null) return '';
  return [
    if (attrs['phi_days'] != null) l.phiDays('${attrs['phi_days']}'),
    if (attrs['rei_hours'] != null) l.reiHours('${attrs['rei_hours']}'),
    if (attrs['dose_max'] != null) l.doseMax('${attrs['dose_max']} ${attrs['dose_unit'] ?? ''}'.trim()),
  ].join(' · ');
}

import '../../../l10n/gen/app_localizations.dart';

const priorities = ['low', 'normal', 'high', 'urgent'];
const observationKinds = [
  'pest',
  'disease',
  'weed',
  'nutrient',
  'health',
  'growth',
  'flowering',
  'fruit',
  'damage',
  'weather',
];

String priorityLabel(AppLocalizations l, String p) => switch (p) {
  'low' => l.priority_low,
  'high' => l.priority_high,
  'urgent' => l.priority_urgent,
  _ => l.priority_normal,
};

String statusLabel(AppLocalizations l, String s) => switch (s) {
  'in_progress' => l.status_in_progress,
  'done' => l.status_done,
  'cancelled' => l.status_cancelled,
  'blocked' => l.status_blocked,
  _ => l.status_todo,
};

String kindLabel(AppLocalizations l, String k) => switch (k) {
  'disease' => l.kind_disease,
  'weed' => l.kind_weed,
  'nutrient' => l.kind_nutrient,
  'health' => l.kind_health,
  'growth' => l.kind_growth,
  'flowering' => l.kind_flowering,
  'fruit' => l.kind_fruit,
  'damage' => l.kind_damage,
  'weather' => l.kind_weather,
  _ => l.kind_pest,
};

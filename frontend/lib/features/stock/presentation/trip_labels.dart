import '../../../l10n/gen/app_localizations.dart';

/// Labels shared by the trip list, trip page and sale page (M13-B4); kept apart so the screens stay deferred.
String tripStatusText(AppLocalizations l, String s) => switch (s) {
  'planned' => l.trip_status_planned,
  'en_route' => l.trip_status_en_route,
  'delivered' => l.trip_status_delivered,
  'cancelled' => l.trip_status_cancelled,
  _ => s,
};

String tripConditionLabel(AppLocalizations l, String c) => switch (c) {
  'good' => l.trip_cond_good,
  'damaged' => l.trip_cond_damaged,
  'partial' => l.trip_cond_partial,
  'rejected' => l.trip_cond_rejected,
  _ => c,
};

/// Local "yyyy-mm-dd hh:mm" of an ISO time ("—" when missing).
String tripTime(Object? iso) {
  final t = DateTime.tryParse('${iso ?? ''}')?.toLocal();
  if (t == null) return '—';
  String two(int x) => x.toString().padLeft(2, '0');
  return '${t.year}-${two(t.month)}-${two(t.day)} ${two(t.hour)}:${two(t.minute)}';
}

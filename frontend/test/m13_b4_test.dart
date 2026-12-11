import 'package:app/features/stock/presentation/trip_labels.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/l10n/gen/app_localizations_en.dart';
import 'package:app/l10n/gen/app_localizations_hi.dart';
import 'package:flutter_test/flutter_test.dart';

// M13-B4 trips: the shared labels. The screens are in the screen matrix (responsive_test "Trips: …") and the
// Android e2e (plan a trip from a sale, depart, a typed reading out of range, deliver).
void main() {
  final AppLocalizations en = AppLocalizationsEn(), hi = AppLocalizationsHi();

  test('every trip status and condition has a label in both languages', () {
    for (final l in [en, hi]) {
      for (final s in ['planned', 'en_route', 'delivered', 'cancelled']) {
        expect(tripStatusText(l, s), isNot(s));
      }
      for (final c in ['good', 'damaged', 'partial', 'rejected']) {
        expect(tripConditionLabel(l, c), isNot(c));
      }
    }
    expect(tripStatusText(en, 'en_route'), 'On the road');
  });

  test('trip times are local and padded; missing is a dash', () {
    final t = DateTime(2026, 3, 4, 5, 6).toUtc().toIso8601String();
    expect(tripTime(t), '2026-03-04 05:06');
    expect(tripTime(null), '—');
    expect(tripTime('nonsense'), '—');
  });

  test('excursion and gap texts carry the numbers', () {
    expect(en.trip_excursion('9', '40'), 'Out of range: 9 °C for 40 min');
    expect(en.trip_gap('90'), 'No reading for 90 min');
  });
}

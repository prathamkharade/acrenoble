import 'package:app/core/format/org_format.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('India defaults: lakh grouping, rupee, dd/MM/yyyy, acres', () {
    const f = OrgFormat();
    expect(f.money(150000), '₹1,50,000.00');
    expect(f.date(DateTime(2026, 12, 5)), '05/12/2026');
    expect(f.area(4046.8564224 * 2.5, 4046.8564224), '2.5 acre');
  });

  test('org overrides apply', () {
    final f = OrgFormat.fromJson({'date_format': 'yyyy-MM-dd', 'time_format': 24, 'area_unit': 'guntha', 'currency_symbol': '₹', 'locale': 'en_IN'});
    expect(f.date(DateTime(2026, 1, 2)), '2026-01-02');
    expect(f.time(DateTime(2026, 1, 2, 15, 4)), '15:04');
    expect(f.area(1011.7141056, 101.17141056), '10 guntha');
  });
}

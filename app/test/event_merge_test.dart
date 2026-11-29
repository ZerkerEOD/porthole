import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/event_merge.dart';
import 'package:porthole/models.dart';

Event e(int seq, [String text = '']) => Event.fromJson({'seq': seq, 'type': 'user', 'text': text});
List<int> seqs(List<Event> evs) => [for (final x in evs) x.seq];

void main() {
  test('new events go on the end and are reported', () {
    final list = [e(1), e(2)];
    final added = mergeEvents(list, [e(3), e(4)]);
    expect(seqs(list), [1, 2, 3, 4]);
    expect(seqs(added), [3, 4]);
  });

  test('a replayed page adds nothing, whatever number the transcript starts at', () {
    for (final first in [0, 1]) {
      final list = [e(first), e(first + 1), e(first + 2)];
      final held = List.of(list);
      for (var i = 0; i < 3; i++) {
        expect(mergeEvents(list, [e(first), e(first + 1), e(first + 2)]), isEmpty, reason: 'starting at $first, replay ${i + 1}');
      }
      expect(seqs(list), [first, first + 1, first + 2]);
      for (var i = 0; i < list.length; i++) {
        expect(identical(list[i], held[i]), isTrue, reason: 'an event already held keeps its object');
      }
    }
  });

  test('a replay that overlaps the end adds only the tail', () {
    final list = [e(1), e(2), e(3)];
    expect(seqs(mergeEvents(list, [e(2), e(3), e(4), e(5)])), [4, 5]);
    expect(seqs(list), [1, 2, 3, 4, 5]);
  });

  test('older events go in front, a hole is filled, and order is kept', () {
    final list = [e(10), e(11), e(14)];
    expect(seqs(mergeEvents(list, [e(8), e(9)])), [8, 9]);
    expect(seqs(mergeEvents(list, [e(13), e(12), e(11)])), [12, 13]);
    expect(seqs(list), [8, 9, 10, 11, 12, 13, 14]);
  });

  test('a batch that arrives before the page it belongs after is merged, not dropped', () {
    final list = <Event>[];
    mergeEvents(list, [e(6), e(7)]); // the live push came first
    mergeEvents(list, [e(1), e(2), e(3), e(4), e(5), e(6), e(7)]); // then the page
    expect(seqs(list), [1, 2, 3, 4, 5, 6, 7]);
  });

  test('duplicates inside one batch count once', () {
    final list = <Event>[];
    expect(seqs(mergeEvents(list, [e(1), e(1), e(2), e(2)])), [1, 2]);
    expect(seqs(list), [1, 2]);
  });
}

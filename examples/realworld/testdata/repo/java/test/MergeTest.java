import java.util.Arrays;

public class MergeTest {
    static void check(String name, int[][] in, int[][] want) {
        int[][] got = IntervalMerger.merge(in);
        if (!Arrays.deepEquals(got, want)) {
            throw new AssertionError(name + ": got " + Arrays.deepToString(got) + ", want " + Arrays.deepToString(want));
        }
        System.out.println("PASS " + name);
    }

    public static void main(String[] args) {
        check("unsorted input", new int[][]{{8, 10}, {1, 3}, {2, 6}}, new int[][]{{1, 6}, {8, 10}});
        check("touching intervals merge", new int[][]{{1, 3}, {3, 5}}, new int[][]{{1, 5}});
    }
}

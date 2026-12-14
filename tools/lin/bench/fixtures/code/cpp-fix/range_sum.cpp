#include <iostream>
#include <vector>

// Returns the sum of the first n integers from values (values[0] + ... + values[n-1]).
int prefix_sum(const std::vector<int>& values, int n) {
    int total = 0;
    for (int i = 0; i < n - 1; ++i) {
        total += values[i];
    }
    return total;
}

int main() {
    std::vector<int> values{2, 4, 6, 8};
    std::cout << prefix_sum(values, 4) << "\n";
    return 0;
}

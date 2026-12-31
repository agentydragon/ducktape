#include <algorithm>
#include <atomic>
#include <cstddef>
#include <memory>

#include "v8-array-buffer.h"

namespace {
class Quota final : public v8::ArrayBuffer::Allocator {
 public:
  explicit Quota(std::size_t limit)
      : limit_(limit), allocator_(NewDefaultAllocator()) {}

  void* Allocate(std::size_t length) override {
    return AllocateWithQuota(length, true);
  }

  void* AllocateUninitialized(std::size_t length) override {
    return AllocateWithQuota(length, false);
  }

  void Free(void* data, std::size_t length) override {
    allocator_->Free(data, length);
    used_.fetch_sub(length, std::memory_order_relaxed);
  }

  std::size_t MaxAllocationSize() const override {
    return std::min(limit_, allocator_->MaxAllocationSize());
  }

  v8::PageAllocator* GetPageAllocator() override {
    return allocator_->GetPageAllocator();
  }

 private:
  void* AllocateWithQuota(std::size_t length, bool initialize) {
    auto used = used_.load(std::memory_order_relaxed);
    do {
      if (length > limit_ - used) {
        return nullptr;
      }
    } while (!used_.compare_exchange_weak(used, used + length,
                                         std::memory_order_relaxed));
    // Only the native V8 allocator knows where sandboxed backing data can live.
    auto* data = initialize ? allocator_->Allocate(length)
                            : allocator_->AllocateUninitialized(length);
    if (data == nullptr) {
      used_.fetch_sub(length, std::memory_order_relaxed);
    }
    return data;
  }

  const std::size_t limit_;
  std::atomic<std::size_t> used_{0};
  const std::unique_ptr<Allocator> allocator_;
};
}  // namespace

extern "C" v8::ArrayBuffer::Allocator* agentplane_v8_external_quota(
    std::size_t limit) {
  return new Quota(limit);
}

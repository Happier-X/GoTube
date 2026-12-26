import { fireEvent, render } from '@testing-library/react';
import type { ImgHTMLAttributes } from 'react';

import CinemaHero from '../CinemaHero';

jest.mock('../ProxyImage', () => ({
  __esModule: true,
  default: ({ originalSrc, ...props }: ImgHTMLAttributes<HTMLImageElement> & { originalSrc: string }) =>
    <img {...props} alt='' src={originalSrc} />,
}));

it('轮播跳过竖图和失效横图，不将竖图用于过渡', () => {
  const reject = jest.fn();
  const hero = (backdrop?: string) => (
    <CinemaHero title='首页' onInvalidBackdrop={reject}
      feature={{ title: '影片', poster: '/poster.jpg', backdrop }} />
  );
  const { container, rerender } = render(hero('/portrait.jpg'));
  const image = () => container.querySelector('img')!;
  Object.defineProperties(image(), {
    naturalWidth: { value: 600 },
    naturalHeight: { value: 900 },
  });
  fireEvent.load(image());
  expect(reject).toHaveBeenCalledWith('/portrait.jpg');
  rerender(hero('/broken.jpg'));
  expect(container.querySelectorAll('img')).toHaveLength(1);
  fireEvent.error(image());
  expect(reject).toHaveBeenCalledWith('/broken.jpg');
  rerender(hero());
  expect(container.querySelectorAll('img')).toHaveLength(1);
  expect(image().classList.contains('cinema-backdrop-poster')).toBe(true);
});
